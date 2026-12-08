package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/contextengine"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func TestDaemonContextHookUsesOwnedLibraryAndScopedBundle(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	u, _ := seedAccount(t, f, "spawn-context-root", true)
	cwd := t.TempDir()
	ws, err := workspaces.New(f.store).Create(context.Background(), "Spawn context", cwd, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := ownedStateDirectory(context.Background(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	library := contextengine.NewLibrary(filepath.Join(dir, "library"))
	if err = library.PutSoul("spawn-guide", "Synthetic spawn instructions"); err != nil {
		t.Fatal(err)
	}
	if err = library.SetDefaultSoul("spawn-guide"); err != nil {
		t.Fatal(err)
	}
	hook, err := newContextSpawnHook(context.Background(), f.store, BootOptions{Home: func() (string, bool) { return home, true }})
	if err != nil {
		t.Fatal(err)
	}
	inj, err := hook.BeforeSpawn(context.Background(), ws, cwd, "claude", &sessionmanager.SpawnContext{Namespace: "private-session", ExtraContextMD: "Only this session"})
	if err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "context", "sessions", "private-session", "claude", contextengine.EncodeCWD(cwd))
	raw, err := os.ReadFile(filepath.Join(bundle, "CONTEXT.md"))
	if err != nil || !strings.Contains(string(raw), "Synthetic spawn instructions") || !strings.Contains(string(raw), "Only this session") {
		t.Fatalf("missing real scoped context: %q, %v", raw, err)
	}
	if !strings.Contains(strings.Join(inj.Args, "\n"), "--append-system-prompt-file="+filepath.Join(bundle, "CONTEXT.md")) {
		t.Fatal(inj)
	}
}

func TestIntegratedActualContextLibraryAndOwnedMaterialization(t *testing.T) {
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	root, token := seedAccount(t, f, "context-root", true)
	_, outside := seedAccount(t, f, "context-other", false)
	dir, e := ownedStateDirectory(context.Background(), f.store)
	if e != nil {
		t.Fatal(e)
	}
	library := contextengine.NewLibrary(filepath.Join(dir, "library"))
	if e = library.PutSoul("guide", "Only synthetic instructions"); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "PUT", "/api/v1/library/default-soul", `{"name":"guide"}`, token, nil)
	status(t, w, 200)
	if library.DefaultSoul() == nil || *library.DefaultSoul() != "guide" {
		t.Fatal("handler did not use actual owned library")
	}
	// The Go wrapper may place t.TempDir beneath the checkout. Keep the
	// source-scan fixture outside it so ancestor .git/info/exclude growth from
	// unrelated tests cannot consume the real repo-map engine's 400 ms budget.
	cwd, e := os.MkdirTemp("/tmp", "otto-context-repo-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := os.RemoveAll(cwd); e != nil {
			t.Errorf("remove owned context repository fixture: %v", e)
		}
	})
	ws, e := workspaces.New(f.store).Create(context.Background(), "Context", cwd, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/context"
	status(t, call(t, f.app.handler, "PUT", path, `{"extra_context_md":"isolated context"}`, outside, nil), 403)
	status(t, call(t, f.app.handler, "PUT", path, `{"extra_context_md":"isolated context"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200)
	w = call(t, f.app.handler, "POST", path+"/preview", `{"provider":"claude"}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "isolated context") || !strings.Contains(w.Body.String(), "Only synthetic instructions") {
		t.Fatal(w.Body.String())
	}
	bundle := filepath.Join(dir, "context", "claude", contextengine.EncodeCWD(cwd))
	if _, e = os.Stat(bundle); !os.IsNotExist(e) {
		t.Fatal("preview wrote owned bundle", e)
	}
	w = call(t, f.app.handler, "POST", path+"/materialize?provider=claude", "", token, nil)
	status(t, w, 200)
	raw, e := os.ReadFile(filepath.Join(bundle, "CONTEXT.md"))
	if e != nil || !strings.Contains(string(raw), "isolated context") {
		t.Fatal(string(raw), e)
	}
	for _, suffix := range []string{"", "/materialize", "/preview"} {
		method := "POST"
		body := `{}`
		if suffix == "" {
			method = "GET"
			body = ""
		}
		status(t, call(t, f.app.handler, method, "/api/v1/workspaces/scratch/context"+suffix, body, token, nil), 404)
	}
	w = call(t, f.app.handler, "PATCH", path, "", "", nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD,PUT" {
		t.Fatal(w.Header())
	}
	if e = os.WriteFile(filepath.Join(cwd, "fixture.go"), []byte("package fixture\nfunc Hello() {}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "PUT", path, `{"include_repo_map":true}`, token, nil), 200)
	w = call(t, f.app.handler, "POST", path+"/preview", `{"provider":"claude"}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Hello") || !strings.Contains(w.Body.String(), "fixture.go") {
		t.Fatal("actual repository map missing", w.Body.String())
	}
}
