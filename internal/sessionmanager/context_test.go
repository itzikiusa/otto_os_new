package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
)

func TestRealLaunchContextHookInjectsArtifactAndRematerializesAtRestart(t *testing.T) {
	m, _, _, ws := fixture(t)
	var lock sync.Mutex
	version := "first"
	calls := 0
	m.options.PreSpawnHook = PreSpawnHookFunc(func(ctx context.Context, workspace workspaces.Workspace, cwd, provider string, scope *SpawnContext) (Injection, error) {
		lock.Lock()
		defer lock.Unlock()
		calls++
		if workspace.ID != ws.ID || cwd != ws.RootPath || provider != "fixture-context" || scope != nil {
			t.Errorf("hook scope workspace=%+v cwd=%s provider=%s scope=%+v", workspace, cwd, provider, scope)
		}
		artifact := filepath.Join(m.options.Home, "bundle-version")
		if e := os.WriteFile(artifact, []byte(version), 0600); e != nil {
			return Injection{}, e
		}
		return Injection{Args: []string{"--context-version", version}, Env: [][2]string{{"FIXTURE_CONTEXT_VERSION", version}}}, nil
	})
	provider := "fixture-context"
	spec := pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf '%s' "$FIXTURE_CONTEXT_VERSION" > "$HOME/child-context"; while IFS= read -r line; do :; done`}, CWD: &ws.RootPath, Env: [][2]string{}}
	s, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &spec)
	if e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual child did not receive initial context", func() bool {
		b, _ := os.ReadFile(filepath.Join(m.options.Home, "child-context"))
		return string(b) == "first"
	})
	lock.Lock()
	version = "second"
	lock.Unlock()
	if _, e = m.Restart(context.Background(), s.ID, &spec); e != nil {
		t.Fatal(e)
	}
	eventually(t, "actual restarted child reused stale context", func() bool {
		b, _ := os.ReadFile(filepath.Join(m.options.Home, "child-context"))
		return string(b) == "second"
	})
	lock.Lock()
	defer lock.Unlock()
	if calls != 2 {
		t.Fatalf("context provision count=%d", calls)
	}
}
func TestContextProvisionFailureRetainsSourceBestEffortActualLaunch(t *testing.T) {
	m, _, _, ws := fixture(t)
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		return Injection{}, errors.New("disposable provision failure")
	})
	provider := "fixture-context"
	s, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", "printf 'still-started'; while IFS= read -r line; do :; done"}, CWD: &ws.RootPath, Env: [][2]string{}})
	if e != nil {
		t.Fatal(e)
	}
	eventually(t, "best effort hook failure prevented actual command", func() bool { return strings.Contains(string(m.LiveHandle(s.ID).Scrollback(100)), "still-started") })
}
