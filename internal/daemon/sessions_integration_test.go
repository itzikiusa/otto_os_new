package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/accountsrepo"
	"strings"
	"testing"
	"time"

	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestDaemonNamedAccountLookupUsesActualOwnerRepository(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	u, token := seedAccount(t, f, "named-owner", true)
	other, _ := seedAccount(t, f, "other-account-owner", false)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Private account workspace", home, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	account, err := accountsrepo.New(f.store).Create(context.Background(), u.ID, "codex", "Private Codex")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := accountsrepo.New(f.store).Create(context.Background(), other.ID, "claude", "Other owner's account")
	if err != nil {
		t.Fatal(err)
	}
	// These refusals must happen before resolving or launching a provider CLI.
	for _, tc := range []struct {
		id     string
		code   int
		detail string
	}{
		{account.ID, 400, "selected account belongs to a different provider"},
		{foreign.ID, 404, "provider account is missing or belongs to another user"},
	} {
		body, _ := json.Marshal(map[string]any{"kind": "agent", "provider": "claude", "meta": map[string]string{"account_id": tc.id}})
		w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/sessions", string(body), token, nil)
		status(t, w, tc.code)
		if !strings.Contains(w.Body.String(), tc.detail) {
			t.Fatal(w.Body.String())
		}
	}
	rows, err := f.app.sessions.ListByWorkspace(context.Background(), ws.ID)
	if err != nil || len(rows) != 0 {
		t.Fatalf("refusal persisted sessions: %#v %v", rows, err)
	}
}

func TestIntegratedSessionsUseActualManagerAndOwnedShutdown(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
	})
	u, token := seedAccount(t, f, "root", true)
	_, outsider := seedAccount(t, f, "outsider", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/sessions", "", "", nil), 401)
	w := call(t, f.app.handler, "GET", "/api/v1/sessions", "", token, nil)
	status(t, w, 200)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty session list must be a real empty array: %s", w.Body.String())
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/sessions", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/sessions", "", outsider, nil), 403)
	if f.app.sessions == nil {
		t.Fatal("daemon did not compose its actual session manager")
	}
	ws, err := workspaces.New(f.store).Create(context.Background(), "Private shell", home, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	provider := "shell"
	row, err := f.app.sessions.Create(context.Background(), ws, u.ID,
		sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: json.RawMessage(`{}`)},
		&pty.CommandSpec{Program: "/bin/sh", CWD: &home, Env: [][2]string{{"HISTFILE", "/dev/null"}, {"PS1", ""}}})
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/sessions/"+row.ID, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/"+row.ID+"/input", `{"text":"printf 'REAL_%s\\n' 'SESSION_READY'","submit":true}`, token, nil), 200)
	deadline := time.Now().Add(3 * time.Second)
	for {
		w = call(t, f.app.handler, "GET", "/api/v1/sessions/"+row.ID+"/screen", "", token, nil)
		status(t, w, 200)
		if strings.Contains(w.Body.String(), "REAL_SESSION_READY") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("actual shell did not execute submitted input: %s", w.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/"+row.ID+"/kill", `{}`, token, nil), 200)
	created := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/sessions", `{"kind":"agent","provider":"shell","title":"Actual private shell"}`, token, nil)
	status(t, created, 200)
	shellID, ok := jsonBody(t, created)["id"].(string)
	if !ok || !f.app.sessions.IsLive(shellID) {
		t.Fatalf("HTTP creation did not launch a real shell: %s", created.Body.String())
	}
	f.app.Close()
	if f.app.sessions.IsLive(row.ID) || f.app.sessions.IsLive(shellID) {
		t.Fatal("owned daemon shutdown retained a local live process")
	}
}
