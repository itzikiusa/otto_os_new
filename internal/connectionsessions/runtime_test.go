package connectionsessions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectioncmd"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type fixture struct {
	ctx                          context.Context
	store                        *state.Store
	manager                      *sessionmanager.Manager
	runtime                      *Runtime
	repo                         *connectionsrepo.ConnectionsRepo
	secrets                      secrets.SecretStore
	workspace                    workspaces.Workspace
	owner                        identity.User
	tokens                       *auth.Repo
	ownerToken, rootToken, shell string
	handler                      http.Handler
}

func setup(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir, home := t.TempDir(), t.TempDir()
	s, e := state.Open(ctx, filepath.Join(dir, "connections.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, id := range []string{"owner", "root", "other"} {
		must(t, s, `INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'fixture',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root")
	}
	owner, e := identity.New(s).Get(ctx, "owner")
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "private fixture", home, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(s).SetMember(ctx, ws.ID, "owner", workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(s).SetGrants(ctx, "owner", []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	shell := filepath.Join(t.TempDir(), "fixture-shell")
	script := `#!/bin/sh
stty -echo
printf 'LOCAL_FIXTURE_READY\n'
printf 'PROGRAM:%s\n' "${0##*/}"
for arg in "$@"; do printf 'ARG:%s\n' "$arg"; done
if [ -n "$MYSQL_PWD" ]; then printf 'MYSQL:%s\n' "$MYSQL_PWD"; fi
if [ -n "$REDISCLI_AUTH" ]; then printf 'REDIS:%s\n' "$REDISCLI_AUTH"; fi
if [ -n "$PGPASSWORD" ]; then printf 'POSTGRES:%s\n' "$PGPASSWORD"; fi
while IFS= read -r line; do printf 'INPUT:%s\n' "$line"; done
`
	if e = os.WriteFile(shell, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	bin := filepath.Dir(shell)
	for _, name := range []string{"ssh", "mysql", "redis-cli", "mongosh", "clickhouse-client", "psql"} {
		if e = os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	bus, e := events.NewBus(1024)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	manager := sessionmanager.New(sessionsrepo.New(s), bus, meta.NewRegistry(nil, meta.Host{ResolvesOnPath: func(string) bool { return false }}), sessionmanager.Options{DataDir: dir, Home: home, Isolated: true})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if _, e := manager.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	runtime, e := New(ctx, s, manager, Options{Terminal: func() sshplan.TerminalOptions { return sshplan.TerminalOptions{Shell: shell} }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(runtime.Close)
	tokens := auth.New(s)
	ownerToken, e := tokens.Issue(ctx, "owner")
	if e != nil {
		t.Fatal(e)
	}
	rootToken, e := tokens.Issue(ctx, "root")
	if e != nil {
		t.Fatal(e)
	}
	f := &fixture{ctx, s, manager, runtime, connectionsrepo.New(s), secrets.NewFileStore(t.TempDir()), ws, owner, tokens, ownerToken, rootToken, shell, nil}
	h, e := connectionshttp.New(connectionshttp.Options{Repo: f.repo, Secrets: f.secrets, Policy: connectionshttp.NewPolicy(s), Validate: connectioncmd.Validate, Open: runtime.Open, Resolve: func(r *http.Request) (auth.Context, error) {
		return tokens.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}})
	if e != nil {
		t.Fatal(e)
	}
	f.handler = h
	return f
}
func must(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if _, e := s.Writer.Exec(q, args...); e != nil {
		t.Fatal(e)
	}
}
func ptr[T any](v T) *T { return &v }
func profile(t *testing.T, f *fixture, kind connectionsrepo.ConnectionKind, params string, first *string) connectionsrepo.Connection {
	t.Helper()
	c, e := f.repo.Create(f.ctx, connectionsrepo.NewConnection{Name: "Saved " + kind.String(), Kind: kind, Params: json.RawMessage(params), CreatedBy: "owner", FirstCommand: first})
	if e != nil {
		t.Fatal(e)
	}
	_, e = access.NewResourceAccessRepo(f.store).InitializeOwnerPolicy(f.ctx, access.Connection, c.ID, "owner", []string{"discover", "shell"}, []string{}, access.AccessActor{RealUserID: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func open(t *testing.T, f *fixture, c connectionsrepo.Connection, token, body string) (*httptest.ResponseRecorder, sessionmodel.Session) {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/v1/connections/"+c.ID+"/open", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	var s sessionmodel.Session
	if w.Code == 200 {
		if e := json.Unmarshal(w.Body.Bytes(), &s); e != nil {
			t.Fatal(e, w.Body.String())
		}
	}
	return w, s
}
func await(t *testing.T, f *fixture, id, needle string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		h := f.manager.LiveHandle(id)
		if h != nil && strings.Contains(string(h.Scrollback(4000)), needle) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("private fixture output missing %q", needle)
		}
		time.Sleep(time.Millisecond)
	}
}
func TestOpenEverySourceKindStartsActualFixtureProcessAndRecency(t *testing.T) {
	f := setup(t)
	for _, tt := range []struct {
		kind            connectionsrepo.ConnectionKind
		params, program string
	}{{connectionsrepo.SSH, `{"host":"fixture.invalid","user":"fixture"}`, "ssh"}, {connectionsrepo.Mysql, `{"host":"fixture.invalid","user":"fixture"}`, "mysql"}, {connectionsrepo.Redis, `{"host":"fixture.invalid"}`, "redis-cli"}, {connectionsrepo.Mongodb, `{"conn_string":"mongodb://fixture.invalid/db"}`, "mongosh"}, {connectionsrepo.Clickhouse, `{"host":"fixture.invalid"}`, "clickhouse-client"}, {connectionsrepo.Postgres, `{"host":"fixture.invalid","user":"fixture"}`, "psql"}, {connectionsrepo.Custom, `{"command_template":"` + f.shell + `"}`, "fixture-shell"}} {
		t.Run(tt.kind.String(), func(t *testing.T) {
			c := profile(t, f, tt.kind, tt.params, nil)
			w, s := open(t, f, c, f.rootToken, `{"workspace_id":"`+f.workspace.ID+`"}`)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if s.Kind != sessionmodel.Connection || s.Provider != tt.kind.String() || s.ConnectionID == nil || *s.ConnectionID != c.ID || s.Title != c.Name || s.CWD != f.workspace.RootPath || s.CreatedBy != "root" {
				t.Fatal(s)
			}
			await(t, f, s.ID, "PROGRAM:"+tt.program)
			stored, e := f.repo.Get(f.ctx, c.ID)
			if e != nil || stored.LastOpenedAt == nil {
				t.Fatal("successful real spawn not stamped", e)
			}
			if e = f.manager.KillSession(f.ctx, s.ID); e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestOpenPreservesSecretEnvAndNeverPersistsMaterializedCredential(t *testing.T) {
	f := setup(t)
	c := profile(t, f, connectionsrepo.Mysql, `{"host":"fixture.invalid","user":"fixture"}`, nil)
	key := "fixture-key"
	if e := f.secrets.Put(key, "SYNTHETIC-CREDENTIAL"); e != nil {
		t.Fatal(e)
	}
	must(t, f.store, `UPDATE connections SET secret_ref=? WHERE id=?`, key, c.ID)
	w, s := open(t, f, c, f.rootToken, `{"workspace_id":"`+f.workspace.ID+`","title":"Explicit"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	await(t, f, s.ID, "MYSQL:SYNTHETIC-CREDENTIAL")
	if s.Title != "Explicit" || strings.Contains(w.Body.String(), "SYNTHETIC-CREDENTIAL") {
		t.Fatal("credential leaked into session", s.Title)
	}
	var meta string
	if e := f.store.Reader.QueryRow(`SELECT meta_json FROM sessions WHERE id=?`, s.ID).Scan(&meta); e != nil || strings.Contains(meta, "SYNTHETIC-CREDENTIAL") {
		t.Fatal("credential persisted", e)
	}
}
func TestOpenSourceGovernedDBAndWorkspaceRestrictions(t *testing.T) {
	f := setup(t)
	db := profile(t, f, connectionsrepo.Mysql, `{"host":"fixture.invalid"}`, nil)
	w, _ := open(t, f, db, f.ownerToken, `{"workspace_id":"`+f.workspace.ID+`"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "governed database/custom") {
		t.Fatal(w.Code, w.Body.String())
	}
	c := profile(t, f, connectionsrepo.SSH, `{}`, nil)
	w, _ = open(t, f, c, f.ownerToken, "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := workspaces.New(f.store).SetMember(f.ctx, f.workspace.ID, "owner", workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	w, s := open(t, f, c, f.ownerToken, `{"workspace_id":"`+f.workspace.ID+`"}`)
	if w.Code != 200 {
		t.Fatal("enforced SSH viewer attach denied", w.Code, w.Body.String())
	}
	await(t, f, s.ID, "PROGRAM:fixture-shell")
	must(t, f.store, `UPDATE users SET disabled=1 WHERE id='owner'`)
	w, _ = open(t, f, c, f.ownerToken, `{"workspace_id":"`+f.workspace.ID+`"}`)
	if w.Code != 401 && w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestFirstCommandSurvivesRequestCancellationButRechecksCurrentAuthority(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(map[bool]string{false: "send", true: "revoke"}[revoke], func(t *testing.T) {
			f := setup(t)
			c := profile(t, f, connectionsrepo.SSH, `{}`, ptr("first-fixture-command"))
			ctx, cancel := context.WithCancel(f.ctx)
			spec, _, e := connectioncmd.BuildCommand(c, nil, sshplan.TerminalOptions{Shell: f.shell})
			if e != nil {
				t.Fatal(e)
			}
			s, e := f.runtime.SpawnConnection(ctx, f.workspace.ID, "owner", c, spec, c.FirstCommand, nil)
			if e != nil {
				t.Fatal(e)
			}
			cancel()
			if revoke {
				if e := workspaces.New(f.store).SetMember(f.ctx, f.workspace.ID, "owner", workspaces.Viewer); e != nil {
					t.Fatal(e)
				}
			}
			f.runtime.workers.Wait()
			h := f.manager.LiveHandle(s.ID)
			if h == nil {
				t.Fatal("first-command authorization killed process")
			}
			got := strings.Contains(string(h.Scrollback(4000)), "INPUT:first-fixture-command")
			if revoke && got {
				t.Fatal("revoked first command reached process")
			}
			if !revoke {
				await(t, f, s.ID, "INPUT:first-fixture-command")
			}
		})
	}
}
func TestAdhocResourceSessionPreservesMetadataAndOriginalCommand(t *testing.T) {
	f := setup(t)
	meta := json.RawMessage(`{"k8s":{"cluster_id":"fixture-cluster","ns":"shop"},"scope":"kept"}`)
	s, e := f.runtime.SpawnCommand(f.ctx, f.workspace.ID, "owner", "k8s", sshplan.CommandSpec{Program: f.shell, Args: []string{"fixture-arg"}, Env: [][2]string{{"FIXTURE_ONLY", "1"}}}, "Resource terminal", meta)
	if e != nil {
		t.Fatal(e)
	}
	if s.ConnectionID != nil || s.Provider != "k8s" || s.Kind != sessionmodel.Connection || s.Title != "Resource terminal" || !strings.Contains(string(s.Meta), `"cluster_id":"fixture-cluster"`) {
		t.Fatal(s)
	}
	await(t, f, s.ID, "ARG:fixture-arg")
}
func TestRuntimeCloseCancelsPendingFirstCommandJoinsAndRejectsLaterSpawn(t *testing.T) {
	f := setup(t)
	c := profile(t, f, connectionsrepo.SSH, `{}`, ptr("must-not-run"))
	spec, _, e := connectioncmd.BuildCommand(c, nil, sshplan.TerminalOptions{Shell: f.shell})
	if e != nil {
		t.Fatal(e)
	}
	s, e := f.runtime.SpawnConnection(f.ctx, f.workspace.ID, "owner", c, spec, c.FirstCommand, nil)
	if e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	f.runtime.Close()
	if time.Since(start) > time.Second {
		t.Fatal("close waited for canceled timer")
	}
	if strings.Contains(string(f.manager.LiveHandle(s.ID).Scrollback(4000)), "INPUT:must-not-run") {
		t.Fatal("close did not cancel pending command")
	}
	_, e = f.runtime.SpawnCommand(f.ctx, f.workspace.ID, "owner", "custom", spec, "later", nil)
	var typed core.Error
	if !errors.As(e, &typed) || typed.Kind != core.Conflict {
		t.Fatal("closed runtime accepted spawn", e)
	}
	f.runtime.Close()
}
func TestBuildFailureDoesNotCreateSessionOrStampRecency(t *testing.T) {
	f := setup(t)
	c := profile(t, f, connectionsrepo.Custom, `{"command_template":"/definitely-missing-fixture-client"}`, nil)
	w, _ := open(t, f, c, f.rootToken, `{"workspace_id":"`+f.workspace.ID+`"}`)
	if w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
	stored, e := f.repo.Get(f.ctx, c.ID)
	if e != nil || stored.LastOpenedAt != nil {
		t.Fatal("failed spawn stamped recency", e)
	}
	var n int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal("failed spawn retained session", n, e)
	}
}
func TestCloseCancelsAndJoinsAnOpenBlockedOnOwnedState(t *testing.T) {
	f := setup(t)
	c := profile(t, f, connectionsrepo.SSH, `{}`, nil)
	f.store.Reader.SetMaxOpenConns(1)
	held, e := f.store.Reader.Conn(f.ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer held.Close()
	entered := make(chan struct{})
	f.runtime.options.Terminal = func() sshplan.TerminalOptions { close(entered); return sshplan.TerminalOptions{Shell: f.shell} }
	opened := make(chan error, 1)
	go func() {
		_, e := f.runtime.Open(f.ctx, auth.Context{EffectiveUser: f.owner}, c, f.workspace.ID, nil, nil)
		opened <- e
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("open never admitted")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close did not cancel/join state-bound open")
	}
	if e := <-opened; e == nil {
		t.Fatal("canceled open fabricated a session")
	}
	held.Close()
	var n int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestFirstCommandRechecksDisabledIdentityAndResourceGrant(t *testing.T) {
	for _, axis := range []string{"disabled", "resource"} {
		t.Run(axis, func(t *testing.T) {
			f := setup(t)
			c := profile(t, f, connectionsrepo.SSH, `{}`, ptr("must-not-run"))
			spec, _, e := connectioncmd.BuildCommand(c, nil, sshplan.TerminalOptions{Shell: f.shell})
			if e != nil {
				t.Fatal(e)
			}
			s, e := f.runtime.SpawnConnection(f.ctx, f.workspace.ID, "owner", c, spec, c.FirstCommand, nil)
			if e != nil {
				t.Fatal(e)
			}
			if axis == "disabled" {
				must(t, f.store, `UPDATE users SET disabled=1 WHERE id='owner'`)
			} else {
				repo := access.NewResourceAccessRepo(f.store)
				p, e := repo.GetPolicy(f.ctx, access.Connection, c.ID)
				if e != nil {
					t.Fatal(e)
				}
				p.Rules = nil
				if _, e = repo.PutPolicy(f.ctx, p, p.Revision, access.AccessActor{RealUserID: "owner"}); e != nil {
					t.Fatal(e)
				}
			}
			f.runtime.workers.Wait()
			h := f.manager.LiveHandle(s.ID)
			if h == nil {
				t.Fatal("authorization refusal killed child")
			}
			if strings.Contains(string(h.Scrollback(4000)), "INPUT:must-not-run") {
				t.Fatal("revoked delayed command delivered")
			}
		})
	}
}
func TestOpenTitleNoneVersusExplicitEmptyAndWorkspaceBinding(t *testing.T) {
	f := setup(t)
	c := profile(t, f, connectionsrepo.SSH, `{}`, nil)
	w, s := open(t, f, c, f.ownerToken, `{"workspace_id":"`+f.workspace.ID+`","title":""}`)
	if w.Code != 200 || s.Title != "ssh #1" {
		t.Fatal(w.Code, s.Title, w.Body.String())
	}
	must(t, f.store, `UPDATE connections SET workspace_id=? WHERE id=?`, f.workspace.ID, c.ID)
	w, s = open(t, f, c, f.ownerToken, `{"workspace_id":"ignored-when-bound"}`)
	if w.Code != 200 || s.WorkspaceID != f.workspace.ID || s.Title != c.Name {
		t.Fatal(w.Code, s.WorkspaceID, s.Title, w.Body.String())
	}
}
