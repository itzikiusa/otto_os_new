package sessionmcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/rbac"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type sourceFunc func(context.Context, string) ([]ServerSpec, error)

func (f sourceFunc) EnabledServers(c context.Context, w string) ([]ServerSpec, error) { return f(c, w) }

type settingFunc func(context.Context, string) (json.RawMessage, error)

func (f settingFunc) Get(c context.Context, k string) (json.RawMessage, error) { return f(c, k) }

type mcpFixture struct {
	ctx      context.Context
	store    *state.Store
	repo     *sessionsrepo.Repo
	tokens   *auth.Repo
	settings *settings.SettingsRepo
	user, ws string
	l        *Launchers
}

func fixture(t *testing.T) *mcpFixture {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "mcp.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(ctx, "owner", "fixture-hash", "Owner", false)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "fixture", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	return &mcpFixture{ctx, s, sessionsrepo.New(s), auth.New(s), settings.New(s), u.ID, ws.ID, launchers(t)}
}
func (f *mcpFixture) row(t *testing.T, provider, cwd string, meta json.RawMessage) sessionmodel.Session {
	t.Helper()
	if cwd == "" {
		cwd = t.TempDir()
	}
	s, e := f.repo.Create(f.ctx, sessionsrepo.NewSession{WorkspaceID: f.ws, Kind: sessionmodel.Agent, Provider: provider, Title: "fixture", CWD: cwd, CreatedBy: f.user, Meta: meta})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func (f *mcpFixture) service(t *testing.T, source ServerSource) *Service {
	t.Helper()
	s, e := New(f.ctx, Options{Repo: f.repo, Auth: f.tokens, Settings: f.settings, Servers: source, Launchers: f.l, ToolsBinary: "/fixture/ottod", BaseURL: "http://127.0.0.1:fixture", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s
}
func envMap(a [][2]string) map[string]string {
	m := map[string]string{}
	for _, p := range a {
		m[p[0]] = p[1]
	}
	return m
}
func metaDoc(t *testing.T, f *mcpFixture, id string) map[string]any {
	t.Helper()
	s, e := f.repo.Get(f.ctx, id)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e = json.Unmarshal(s.Meta, &m); e != nil {
		t.Fatal(e)
	}
	return m
}
func TestServiceUsesActualAuthAuthorityRotationAndCleanup(t *testing.T) {
	f := fixture(t)
	s := f.row(t, "claude", "", json.RawMessage(`{"source":"manual","mcp_profiles":[" scoped ","bad,comma",3,"scoped",""]}`))
	svc := f.service(t, nil)
	first, e := svc.Prepare(f.ctx, s, nil)
	if e != nil {
		t.Fatal(e)
	}
	env := envMap(first.Env)
	if len(first.Args) != 0 || env["OTTO_MCP_PROFILES"] != "scoped,scoped" || env["OTTO_SESSION_SOURCE"] != "manual" || env["OTTO_SESSION_ID"] != s.ID {
		t.Fatal(first)
	}
	raw := env["OTTO_MCP_TOKEN"]
	a, e := f.tokens.Authenticate(f.ctx, raw)
	if e != nil || a.MCPOnly || a.ManagedSessionID == nil || *a.ManagedSessionID != s.ID {
		t.Fatal(a, e)
	}
	var persisted string
	if e = f.store.Reader.QueryRowContext(f.ctx, "SELECT token_hash FROM auth_sessions WHERE session_scope=?", s.ID).Scan(&persisted); e != nil || persisted != rbac.TokenHash(raw) || persisted == raw {
		t.Fatal("wrong credential persistence", e)
	}
	second, e := svc.Prepare(f.ctx, s, nil)
	if e != nil {
		t.Fatal(e)
	}
	if envMap(second.Env)["OTTO_MCP_TOKEN"] == raw {
		t.Fatal("rotation reused token")
	}
	if _, e = f.tokens.Authenticate(f.ctx, raw); e == nil {
		t.Fatal("old token survived")
	}
	if e = svc.Cleanup(f.ctx, s.CreatedBy, s.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.tokens.Authenticate(f.ctx, envMap(second.Env)["OTTO_MCP_TOKEN"]); e == nil {
		t.Fatal("retired token survived")
	}
	m := metaDoc(t, f, s.ID)
	if !reflect.DeepEqual(m["mcp_servers"], []any{"otto"}) || m["mcp_skipped"] != nil || m["mcp_servers_error"] != nil {
		t.Fatal(m)
	}
}
func TestServiceReviewerNarrowScopeCodexCredsAndPrivateUserEnv(t *testing.T) {
	f := fixture(t)
	u := server("Linear MCP")
	u.Env = map[string]string{"TOKEN": "SYNTHETIC-USER-SECRET"}
	svc := f.service(t, sourceFunc(func(context.Context, string) ([]ServerSpec, error) { return []ServerSpec{u}, nil }))
	s := f.row(t, "codex", "", json.RawMessage(`{"source":"vault-docs-review","browser":true,"mcp_profiles":["review"]}`))
	out, e := svc.Prepare(f.ctx, s, nil)
	if e != nil {
		t.Fatal(e)
	}
	env := envMap(out.Env)
	a, e := f.tokens.Authenticate(f.ctx, env["OTTO_MCP_TOKEN"])
	if e != nil || !a.MCPOnly || !a.MCPInternal || a.MCPScope == nil || a.MCPScope.AllowWrites || a.MCPScope.WorkspaceID == nil || *a.MCPScope.WorkspaceID != f.ws {
		t.Fatal(a, e)
	}
	if len(out.Args) != 18 || strings.Contains(strings.Join(out.Args, " "), env["OTTO_MCP_TOKEN"]) || strings.Contains(strings.Join(out.Args, " "), "SYNTHETIC-USER-SECRET") {
		t.Fatal("credential on argv")
	}
	path := filepath.Join(f.l.temp, "otto-mcp", s.ID+".json")
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, e)
	}
	doc := readConfig(t, path)
	if doc["token"] != env["OTTO_MCP_TOKEN"] || doc["profiles"] != "review" || doc["source"] != "vault-docs-review" {
		t.Fatal("creds mismatch")
	}
	ep := filepath.Join(f.l.temp, "otto-mcp", s.ID+".Linear MCP.env")
	if st, e := os.Stat(ep); e != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, e)
	}
	if e = svc.Cleanup(f.ctx, f.user, s.ID); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{path, ep} {
		if _, e = os.Stat(p); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("credential file survived", e)
		}
	}
}
func TestServiceLookupFaultPreservesManagedUsersAndClearsStaleMetaOnRecovery(t *testing.T) {
	f := fixture(t)
	failed := false
	svc := f.service(t, sourceFunc(func(context.Context, string) ([]ServerSpec, error) {
		if failed {
			return nil, errors.New("fixture lookup unavailable")
		}
		return []ServerSpec{server("jira")}, nil
	}))
	s := f.row(t, "claude", "", json.RawMessage(`{}`))
	if _, e := svc.Prepare(f.ctx, s, nil); e != nil {
		t.Fatal(e)
	}
	failed = true
	if _, e := svc.Prepare(f.ctx, s, nil); e != nil {
		t.Fatal(e)
	}
	d := readConfig(t, filepath.Join(s.CWD, ".mcp.json"))
	if d["mcpServers"].(map[string]any)["jira"] == nil {
		t.Fatal("lookup failure stripped managed entry")
	}
	m := metaDoc(t, f, s.ID)
	if m["mcp_servers_error"] != "fixture lookup unavailable" || m["mcp_skipped"] != nil {
		t.Fatal(m)
	}
	failed = false
	if _, e := svc.Prepare(f.ctx, s, nil); e != nil {
		t.Fatal(e)
	}
	if metaDoc(t, f, s.ID)["mcp_servers_error"] != nil {
		t.Fatal("error not cleared")
	}
}
func TestServiceBrowserUnionOnlyAffectsSharedFilesNotCodexFlags(t *testing.T) {
	f := fixture(t)
	svc := f.service(t, nil)
	cwd := t.TempDir()
	browser := f.row(t, "claude", cwd, json.RawMessage(`{"browser":true}`))
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(cwd, alias); e != nil {
		t.Fatal(e)
	}
	plain := f.row(t, "codex", alias, json.RawMessage(`{}`))
	out, e := svc.Prepare(f.ctx, plain, []string{browser.ID, plain.ID})
	if e != nil {
		t.Fatal(e)
	}
	if len(out.Args) != 6 || strings.Contains(strings.Join(out.Args, " "), "otto-browser") {
		t.Fatal(out.Args)
	}
	d := readConfig(t, filepath.Join(cwd, ".mcp.json"))
	if d["mcpServers"].(map[string]any)["otto-browser"] == nil {
		t.Fatal("browser shared entry lost")
	}
	m := metaDoc(t, f, plain.ID)
	if !reflect.DeepEqual(m["mcp_servers"], []any{"otto"}) {
		t.Fatal(m)
	}
}
func TestServiceSettingsPlumbingAndSourceDefaultOn(t *testing.T) {
	f := fixture(t)
	s := f.row(t, "claude", "", json.RawMessage(`{}`))
	for _, tc := range []struct {
		name      string
		repo      Settings
		authority *auth.Repo
		want      bool
	}{{"no-settings", nil, f.tokens, false}, {"no-auth", f.settings, nil, false}, {"lookup-error-default-on", settingFunc(func(context.Context, string) (json.RawMessage, error) { return nil, errors.New("fixture") }), f.tokens, true}} {
		t.Run(tc.name, func(t *testing.T) {
			svc, e := New(f.ctx, Options{Repo: f.repo, Auth: tc.authority, Settings: tc.repo, Launchers: f.l, ToolsBinary: "/fixture/ottod", BaseURL: "fixture", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
			if e != nil {
				t.Fatal(e)
			}
			defer svc.Close()
			out, e := svc.Prepare(f.ctx, s, nil)
			if e != nil {
				t.Fatal(e)
			}
			if (len(out.Env) > 0) != tc.want {
				t.Fatal(out.Env)
			}
		})
	}
	if e := f.settings.Put(f.ctx, settings.OttoMCPEnabledKey, json.RawMessage(`false`)); e != nil {
		t.Fatal(e)
	}
	svc := f.service(t, nil)
	out, e := svc.Prepare(f.ctx, s, nil)
	if e != nil || len(out.Env) != 0 {
		t.Fatal(out, e)
	}
}
func TestServiceRevocationFailureDoesNotMintReplacement(t *testing.T) {
	f := fixture(t)
	s := f.row(t, "codex", "", json.RawMessage(`{}`))
	svc := f.service(t, nil)
	out, e := svc.Prepare(f.ctx, s, nil)
	if e != nil {
		t.Fatal(e)
	}
	old := envMap(out.Env)["OTTO_MCP_TOKEN"]
	_, e = f.store.Writer.ExecContext(f.ctx, `CREATE TRIGGER fixture_refuse_mcp_revoke BEFORE DELETE ON auth_sessions BEGIN SELECT RAISE(ABORT,'fixture revoke blocked'); END`)
	if e != nil {
		t.Fatal(e)
	}
	out, e = svc.Prepare(f.ctx, s, nil)
	if e != nil || len(out.Env) != 0 {
		t.Fatal("minted despite revoke failure", e)
	}
	var count int
	if e = f.store.Reader.QueryRowContext(f.ctx, "SELECT count(*) FROM auth_sessions WHERE session_scope=?", s.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	if _, e = f.tokens.Authenticate(f.ctx, old); e != nil {
		t.Fatal("original authority changed", e)
	}
	if _, e = os.Stat(filepath.Join(f.l.temp, "otto-mcp", s.ID+".json")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("failed rotation did not remove stale credential file", e)
	}
}
func TestServiceCloseCancelsAndJoinsAdmittedLookupAndRejectsLaterWork(t *testing.T) {
	f := fixture(t)
	started := make(chan struct{})
	finished := make(chan struct{})
	var once sync.Once
	svc := f.service(t, sourceFunc(func(ctx context.Context, _ string) ([]ServerSpec, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		close(finished)
		return nil, ctx.Err()
	}))
	s := f.row(t, "claude", "", json.RawMessage(`{}`))
	returned := make(chan error, 1)
	go func() { _, e := svc.Prepare(f.ctx, s, nil); returned <- e }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("lookup not started")
	}
	svc.Close()
	select {
	case <-finished:
	default:
		t.Fatal("Close did not join callback")
	}
	select {
	case e := <-returned:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("prepare leaked")
	}
	if _, e := svc.Prepare(f.ctx, s, nil); e == nil {
		t.Fatal("closed service admitted work")
	}
}

func TestSettingsFailureDiscardsValueLikeSourceResultOK(t *testing.T) {
	f := fixture(t)
	row := f.row(t, "claude", "", json.RawMessage(`{}`))
	svc, e := New(f.ctx, Options{Repo: f.repo, Auth: f.tokens, Settings: settingFunc(func(context.Context, string) (json.RawMessage, error) {
		return json.RawMessage(`false`), errors.New("lookup failed with partial value")
	}), Launchers: f.l, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if e != nil {
		t.Fatal(e)
	}
	defer svc.Close()
	out, e := svc.Prepare(f.ctx, row, nil)
	if e != nil || len(out.Env) == 0 {
		t.Fatal("source discards failed setting value and defaults enabled", e)
	}
}
func TestSkippedServerReportsEmptyShellKey(t *testing.T) {
	s := server("jira")
	s.Env = map[string]string{"": "synthetic"}
	got := SkippedServers("claude", []ServerSpec{s}, nil)
	if len(got) != 1 || got[0]["reason"] != "its env variable “” isn’t a valid shell variable name" {
		t.Fatal(got)
	}
}
func TestGrokProviderSnapshotPreservesSourceFailedEnvQuirk(t *testing.T) {
	f := fixture(t)
	bad := server("bad")
	bad.Env = map[string]string{"INVALID-KEY": "synthetic"}
	svc := f.service(t, sourceFunc(func(context.Context, string) ([]ServerSpec, error) { return []ServerSpec{bad}, nil }))
	row := f.row(t, "grok", "", json.RawMessage(`{}`))
	if _, e := svc.Prepare(f.ctx, row, nil); e != nil {
		t.Fatal(e)
	}
	d := grokDoc(t, filepath.Join(row.CWD, ".grok", "config.toml"))
	if d["mcp_servers"].(map[string]any)["bad"] != nil {
		t.Fatal("bad server attached")
	}
	m := metaDoc(t, f, row.ID)
	if !reflect.DeepEqual(m["mcp_servers"], []any{"otto", "bad"}) || m["mcp_skipped"] != nil {
		t.Fatal("source claims desired Grok names on successful overall reconcile", m)
	}
}
func TestFailedCodexCredsDoesNotClaimOttoFromBrowserOverrides(t *testing.T) {
	f := fixture(t)
	svc := f.service(t, nil)
	row := f.row(t, "codex", "", json.RawMessage(`{"browser":true}`))
	path := svc.credsPath(row.ID)
	if e := os.MkdirAll(path, 0700); e != nil {
		t.Fatal(e)
	}
	out, e := svc.Prepare(f.ctx, row, nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(out.Args) != 6 || len(out.Env) == 0 || !strings.Contains(strings.Join(out.Args, " "), "otto-browser") {
		t.Fatal("source retains token env despite failed creds", e)
	}
	m := metaDoc(t, f, row.ID)
	if !reflect.DeepEqual(m["mcp_servers"], []any{"otto-browser"}) {
		t.Fatal(m)
	}
}

func TestServiceClosePreservesHeldCredentialAndFreshServiceCleanupUsesDurableOwnership(t *testing.T) {
	f := fixture(t)
	row := f.row(t, "codex", "", json.RawMessage(`{}`))
	svc := f.service(t, nil)
	out, e := svc.Prepare(f.ctx, row, nil)
	if e != nil {
		t.Fatal(e)
	}
	token := envMap(out.Env)["OTTO_MCP_TOKEN"]
	svc.Close()
	if _, e = f.tokens.Authenticate(f.ctx, token); e != nil {
		t.Fatal("handoff Close revoked held process credential", e)
	}
	fresh := f.service(t, nil)
	if e = fresh.Cleanup(f.ctx, row.CreatedBy, row.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.tokens.Authenticate(f.ctx, token); e == nil {
		t.Fatal("new service without volatile index missed durable session ownership")
	}
}
func TestServiceDoesNotReadOrMutateNativeAccountHome(t *testing.T) {
	f := fixture(t)
	home := t.TempDir()
	path := filepath.Join(home, ".codex", "config.toml")
	os.MkdirAll(filepath.Dir(path), 0700)
	body := []byte("# private account-owned configuration\nmodel='account-model'\n")
	os.WriteFile(path, body, 0600)
	svc := f.service(t, nil)
	meta, _ := json.Marshal(map[string]any{"account_id": "selected-account", "provider_home": home})
	row := f.row(t, "codex", "", meta)
	out, e := svc.Prepare(f.ctx, row, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range out.Env {
		if v[0] == "HOME" || v[0] == "CODEX_HOME" || v[0] == "CLAUDE_CONFIG_DIR" {
			t.Fatal("MCP leaf overrides account-home owner", v[0])
		}
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(body) {
		t.Fatal("MCP configuration wrote account home")
	}
}
