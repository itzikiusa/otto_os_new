package sessionmanager

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/pty"
	"otto/internal/sessionmcp"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/workspaces"
)

func enableMCPFixture(t *testing.T, m *Manager) *auth.Repo {
	t.Helper()
	authority := auth.New(m.repo.Pool())
	svc, e := sessionmcp.New(context.Background(), sessionmcp.Options{Repo: m.repo, Auth: authority, Settings: settings.New(m.repo.Pool()), Launchers: sessionmcp.NewLaunchers(sessionmcp.LauncherOptions{TempDir: t.TempDir(), LookupEnv: func(string) (string, bool) { return "", false }}), ToolsBinary: filepath.Join(t.TempDir(), "never-executed-tools"), BaseURL: "http://127.0.0.1:17700"})
	if e != nil {
		t.Fatal(e)
	}
	m.options.MCP = svc
	m.options.Auth = authority
	// The manager borrows this service; retire/join it before closing credentials,
	// and retire the service before fixture's earlier store cleanup.
	t.Cleanup(func() {
		_, _, e := m.ShutdownForRestart(context.Background())
		if e != nil {
			t.Error(e)
		}
		svc.Close()
	})
	return authority
}
func mcpShellSpec(ws workspaces.Workspace) *pty.CommandSpec {
	return &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf '%s' "$OTTO_MCP_TOKEN" > "$HOME/$OTTO_SESSION_ID.token"; while IFS= read -r line; do :; done`}, CWD: &ws.RootPath, Env: [][2]string{}}
}
func mcpChildToken(t *testing.T, m *Manager, id string) string {
	t.Helper()
	var token string
	eventually(t, "actual child credential", func() bool {
		b, _ := os.ReadFile(filepath.Join(m.options.Home, id+".token"))
		token = string(b)
		return token != ""
	})
	return token
}
func TestMCPRealAgentCredentialRetirementAndRotation(t *testing.T) {
	for _, retire := range []string{"kill", "suspend", "archive", "remove", "natural-exit", "cancelled-shutdown"} {
		t.Run(retire, func(t *testing.T) {
			m, r, _, ws := fixture(t)
			authority := enableMCPFixture(t, m)
			provider := "claude"
			spec := mcpShellSpec(ws)
			row, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, spec)
			if e != nil {
				t.Fatal(e)
			}
			raw := mcpChildToken(t, m, row.ID)
			actor, e := authority.Authenticate(context.Background(), raw)
			if e != nil || actor.ManagedSessionID == nil || *actor.ManagedSessionID != row.ID {
				t.Fatalf("credential scope=%+v error=%v", actor, e)
			}
			stored, e := r.Get(context.Background(), row.ID)
			if e != nil || strings.Contains(string(stored.Meta), raw) {
				t.Fatal("credential leaked into session", e)
			}
			if retire == "suspend" {
				if e = m.Suspend(context.Background(), row.ID); e != nil {
					t.Fatal(e)
				}
				if _, e = authority.Authenticate(context.Background(), raw); e == nil {
					t.Fatal("suspended credential remains valid")
				}
				if _, e = m.Restart(context.Background(), row.ID, spec); e != nil {
					t.Fatal(e)
				}
				eventually(t, "fresh credential after restart", func() bool {
					b, _ := os.ReadFile(filepath.Join(m.options.Home, row.ID+".token"))
					return len(b) > 0 && string(b) != raw
				})
				raw = mcpChildToken(t, m, row.ID)
				if _, e = authority.Authenticate(context.Background(), raw); e != nil {
					t.Fatal(e)
				}
				e = m.KillSession(context.Background(), row.ID)
			} else {
				switch retire {
				case "kill":
					e = m.KillSession(context.Background(), row.ID)
				case "archive":
					_, e = m.Archive(context.Background(), row.ID)
				case "remove":
					e = m.Remove(context.Background(), row.ID)
				case "natural-exit":
					e = m.LiveHandle(row.ID).Write([]byte("\x04"))
				case "cancelled-shutdown":
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					_, _, e = m.ShutdownForRestart(ctx)
				}
			}
			if e != nil {
				t.Fatal(e)
			}
			eventually(t, "retired credential rejected", func() bool { _, e := authority.Authenticate(context.Background(), raw); return e != nil })
		})
	}
}
func TestMCPSpawnFailureRevokesAndConnectionDoesNotMint(t *testing.T) {
	m, r, _, ws := fixture(t)
	_ = enableMCPFixture(t, m)
	provider := "claude"
	_, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: filepath.Join(t.TempDir(), "missing"), CWD: &ws.RootPath, Env: [][2]string{}})
	if e == nil {
		t.Fatal("missing executable succeeded")
	}
	var tokens, rows int
	if e = r.Pool().Reader.QueryRow("SELECT COUNT(*) FROM auth_sessions WHERE session_scope IS NOT NULL AND revoked=0").Scan(&tokens); e != nil {
		t.Fatal(e)
	}
	if tokens != 0 {
		t.Fatalf("failed spawn leaked %d credentials", tokens)
	}
	if e = r.Pool().Reader.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&rows); e != nil || rows != 0 {
		t.Fatal(rows, e)
	}
	s := shell(t, m, ws, `while IFS= read -r line; do :; done`)
	if e = r.Pool().Reader.QueryRow("SELECT COUNT(*) FROM auth_sessions WHERE session_scope=?", s.ID).Scan(&tokens); e != nil || tokens != 0 {
		t.Fatal("connection minted MCP", tokens, e)
	}
}
func TestMCPActivationReadSpansProvisionAndLivePublication(t *testing.T) {
	m, _, _, ws := fixture(t)
	enableMCPFixture(t, m)
	entered, release := make(chan struct{}), make(chan struct{})
	m.options.PreSpawnHook = PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *SpawnContext) (Injection, error) {
		close(entered)
		<-release
		return Injection{}, nil
	})
	launched := make(chan error, 1)
	provider := "claude"
	go func() {
		_, e := m.Create(context.Background(), ws, "owner", CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, mcpShellSpec(ws))
		launched <- e
	}()
	<-entered
	writer := make(chan *sessionmcp.Lease, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		lease, e := sessionmcp.ActivationGate().Write(ctx)
		if e != nil {
			writer <- nil
		} else {
			writer <- lease
		}
	}()
	select {
	case lease := <-writer:
		if lease != nil {
			lease.Release()
		}
		close(release)
		<-launched
		t.Fatal("activation mutation overtook in-flight launch")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if e := <-launched; e != nil {
		t.Fatal(e)
	}
	lease := <-writer
	if lease == nil {
		t.Fatal("writer never acquired after publication")
	}
	defer lease.Release()
	if m.LiveCount() != 1 {
		t.Fatal("activation read released before live publication")
	}
}
func TestMCPRestoreSweepsOrphanAndLegacyButPreservesHumanToken(t *testing.T) {
	m, r, _, _ := fixture(t)
	a := enableMCPFixture(t, m)
	ctx := context.Background()
	row, e := r.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "ws", Kind: sessionmodel.Agent, Provider: "claude", Title: "orphan", CWD: t.TempDir(), CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	orphan, _, e := a.IssueSessionAPIToken(ctx, "owner", row.ID)
	if e != nil {
		t.Fatal(e)
	}
	legacyLabel := "otto-mcp:" + row.ID
	legacy, info, e := a.IssueAPIToken(ctx, "owner", &legacyLabel)
	if e != nil {
		t.Fatal(e)
	}
	human, _, e := a.IssueAPIToken(ctx, "owner", &legacyLabel)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.Pool().WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE auth_sessions SET created_at='2026-09-22T00:00:00+00:00' WHERE id=?", info.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = m.RestoreAll(ctx); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{orphan, legacy} {
		if _, e = a.Authenticate(ctx, raw); e == nil {
			t.Fatal("boot orphan credential survived")
		}
	}
	if _, e = a.Authenticate(ctx, human); e != nil {
		t.Fatal("new human token was swept", e)
	}
}
