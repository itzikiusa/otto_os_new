//go:build otto_share_pty_interop

package daemon

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/auth"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

// Root-only opt-in: no provider CLI, installed profile or remote service. The
// actual selected manager owns one /bin/sh PTY in its temporary workspace.
func TestSourceMountedEditorShareCanInputItsSessionActualPTY(t *testing.T) {
	if os.Getenv("OTTO_SHARE_PTY_INTEROP") != "1" {
		t.Fatal("explicit root execution requires OTTO_SHARE_PTY_INTEROP=1 with otto_share_pty_interop build tag")
	}
	f := newShareSourceMountedFixture(t)
	ctx := context.Background()
	workspace, e := workspaces.New(f.f.store).Get(ctx, f.workspaceID)
	if e != nil {
		t.Fatal(e)
	}
	provider := "shell"
	script := `printf 'SHARE_SOURCE_READY\n'; IFS= read -r line; printf 'SHARE_SOURCE_INPUT:%s\n' "$line"; while IFS= read -r line; do :; done`
	row, e := f.f.app.sessions.Create(ctx, workspace, f.root.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &workspace.RootPath, Env: [][2]string{{"HOME", workspace.RootPath}, {"HISTFILE", "/dev/null"}, {"PATH", "/usr/bin:/bin"}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		drain, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := f.f.app.sessions.KillSession(drain, row.ID); e != nil {
			t.Error(e)
		}
	})
	f.session = row
	token := f.share(t, auth.Editor)
	base := "/api/v1/sessions/" + row.ID
	// Both original source editor predicates are required; no fake input200.
	status(t, call(t, f.f.app.handler, "POST", base+"/input", `{"text":"scope-input-fixture","submit":true}`, token, nil), 200)
	status(t, call(t, f.f.app.handler, "GET", base, "", token, nil), 200)
	deadline := time.Now().Add(3 * time.Second)
	for {
		w := call(t, f.f.app.handler, "GET", base+"/screen", "", f.token, nil)
		status(t, w, 200)
		if strings.Contains(w.Body.String(), "SHARE_SOURCE_INPUT:scope-input-fixture") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual private PTY did not execute scoped input", w.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e = f.f.app.sessions.KillSession(ctx, row.ID); e != nil {
		t.Fatal(e)
	}
	if f.f.app.sessions.IsLive(row.ID) {
		t.Fatal("private PTY retained after owned kill")
	}
}
