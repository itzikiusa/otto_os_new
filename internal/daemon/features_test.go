package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestIntegratedWorkspaceConnectionCRUDAndConfiguredSavedOpen(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	// A real private executable tests CLI dispatch without contacting SSH.
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/private-ssh-argv\"\nprintf 'PRIVATE_CONNECTION_PROCESS_READY\\n'\nexec /bin/cat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = vault
	})
	_, token := seedAccount(t, f, "root", true)
	_, outsider := seedAccount(t, f, "outsider", false)
	h := f.app.handler
	status(t, call(t, h, "GET", "/api/v1/workspaces", "", "", nil), 401)
	status(t, call(t, h, "GET", "/api/v1/workspaces/scratch", "", token, nil), 200)
	root := filepath.Join(home, "created")
	raw, _ := json.Marshal(map[string]string{"name": "Workspace", "root_path": root})
	w := call(t, h, "POST", "/api/v1/workspaces", string(raw), token, nil)
	status(t, w, 200)
	id := jsonBody(t, w)["id"].(string)
	ws, err := workspaces.New(f.store).Get(context.Background(), id)
	if err != nil || ws.RootPath != root {
		t.Fatal(ws, err)
	}
	status(t, call(t, h, "PATCH", "/api/v1/workspaces/"+id, `{"name":"Renamed"}`, outsider, nil), 403)
	status(t, call(t, h, "PATCH", "/api/v1/workspaces/"+id, `{"name":"Renamed"}`, token, nil), 200)
	w = call(t, h, "GET", "/api/v1/workspaces/"+id, "", token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "PATCH,DELETE" {
		t.Fatal(w.Header())
	}
	status(t, call(t, h, "GET", "/api/v1/workspaces/"+id+"/members", "", token, nil), 200)
	collection := "/api/v1/workspaces/" + id + "/connections"
	status(t, call(t, h, "POST", collection, `{`, outsider, nil), 403)
	w = call(t, h, "POST", collection, `{"name":"Local SSH","kind":"ssh","params":{"host":"example.invalid","user":"tester"},"secret":"temporary fixture secret"}`, token, nil)
	status(t, w, 200)
	c := jsonBody(t, w)
	cid := c["id"].(string)
	if strings.Contains(w.Body.String(), "temporary fixture secret") {
		t.Fatal("secret leaked")
	}
	ref := c["secret_ref"].(string)
	got, ok, err := vault.Get(ref)
	if err != nil || !ok || got != "temporary fixture secret" {
		t.Fatal("owned secret missing", ok, err)
	}
	w = call(t, h, "GET", collection, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), cid) {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, h, "PATCH", "/api/v1/connections/"+cid+"/pin", `{"pinned":true}`, token, nil), 200)
	for _, action := range []string{"open", "test"} {
		body := `{}`
		if action == "open" {
			body = `{"workspace_id":"` + id + `"}`
		}
		w = call(t, h, "POST", "/api/v1/connections/"+cid+"/"+action, body, token, nil)
		if action == "open" {
			status(t, w, 200)
			session := jsonBody(t, w)
			if session["kind"] != "connection" || session["provider"] != "ssh" || session["connection_id"] != cid {
				t.Fatal(w.Body.String())
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				argv, err := os.ReadFile(filepath.Join(home, "private-ssh-argv"))
				if err == nil && strings.Contains(string(argv), "tester@example.invalid") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("actual private executable did not receive source connection argv: %q %v", argv, err)
				}
				time.Sleep(10 * time.Millisecond)
			}
		} else {
			status(t, w, 200)
			result := jsonBody(t, w)
			if result["ok"] != false || result["message"] != "isolated test executor" || result["latency_ms"] == nil {
				t.Fatal(result)
			}
		}
	}
	status(t, call(t, h, "DELETE", "/api/v1/connections/"+cid, "", token, nil), 204)
	_, ok, err = vault.Get(ref)
	if err != nil || ok {
		t.Fatal("owned secret not deleted", ok, err)
	}
	status(t, call(t, h, "DELETE", "/api/v1/workspaces/"+id, "", token, nil), 204)
}

func TestIntegratedScratchGuardAuthenticationAndFeatureOrder(t *testing.T) {
	f := integrated(t, nil)
	_, root := seedAccount(t, f, "root", true)
	_, outsider := seedAccount(t, f, "other", false)
	for _, path := range []string{"/api/v1/workspaces/scratch/connections", "/api/v1/workspaces/scr%61tch/connections"} {
		status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
		for _, token := range []string{root, outsider} {
			w := call(t, f.app.handler, "GET", path, "", token, nil)
			status(t, w, 404)
			if w.Body.Len() != 0 {
				t.Fatal("scratch denial must be empty", w.Body.String())
			}
		}
	}
	status(t, call(t, f.app.handler, "PATCH", "/api/v1/workspaces/scratch", `{`, root, nil), 409)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch", "", outsider, nil), 403)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/workspaces/scratch/context", `{}`, root, nil), 404)
}

func TestIntegratedManagedWorkspaceWritesAndCorruptBindingFailClosed(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	root, _ := seedAccount(t, f, "root", true)
	_, e := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('binding','Binding',?,'2026-01-01T00:00:00Z'); INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES ('S','binding','agent','claude','S','exited',?,?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"read_only":false}')`, home, home, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), root.ID, "S")
	if e != nil {
		t.Fatal(e)
	}
	// Ordinary workspace writes preserve root on the feature and role axes.
	status(t, call(t, f.app.handler, "PATCH", "/api/v1/workspaces/binding", `{"name":"Agent edit"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/workspaces/binding/members", `{`, token, nil), 403)
	for _, metadata := range []string{`{"read_only":true}`, `{"unused":"\ud800"}`, `{"unused":1e400}`} {
		if _, e = f.store.Writer.Exec("UPDATE sessions SET meta_json=? WHERE id='S'", metadata); e != nil {
			t.Fatal(e)
		}
		status(t, call(t, f.app.handler, "PATCH", "/api/v1/workspaces/binding", `{"name":"Denied"}`, token, nil), 403)
	}
}

func TestIntegratedFeatureRoutesRejectWrongMethodsBeforeAuth(t *testing.T) {
	f := integrated(t, nil)
	for _, tc := range []struct{ path, method, allow string }{
		{"/api/v1/workspaces", "PUT", "GET,HEAD,POST"},
		{"/api/v1/workspaces/scratch", "POST", "GET,HEAD,PATCH,DELETE"},
		{"/api/v1/workspaces/w", "GET", "PATCH,DELETE"},
		{"/api/v1/workspaces/w/members", "POST", "GET,HEAD,PUT"},
		{"/api/v1/workspaces/w/connections", "DELETE", "GET,HEAD,POST"},
		{"/api/v1/connections/c", "GET", "PATCH,DELETE"},
		{"/api/v1/connections/c/duplicate", "GET", "POST"},
		{"/api/v1/connections/c/open", "GET", "POST"},
		{"/api/v1/connections/c/test", "GET", "POST"},
		{"/api/v1/connections/unsaved/test", "GET", "POST"},
		{"/api/v1/connections/c/pin", "POST", "PATCH"},
	} {
		w := call(t, f.app.handler, tc.method, tc.path, "", "", nil)
		status(t, w, 405)
		if w.Body.Len() != 0 || w.Header().Get("Allow") != tc.allow {
			t.Fatal(tc, w.Header(), w.Body.String())
		}
	}
}
