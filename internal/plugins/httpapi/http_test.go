package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/gitcmd"
	"otto/internal/identity"
	"otto/internal/plugins/protocol"
	"otto/internal/plugins/supervisor"
	"otto/internal/secrets"
	"otto/internal/state"
)

type fixture struct {
	store                                *state.Store
	manager                              *supervisor.Manager
	server                               *httptest.Server
	root, member, rootToken, memberToken string
	tokens                               *auth.Repo
	handler                              http.Handler
	grants                               *access.GrantsRepo
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	s, err := pluginHTTPFeatureFixtures.Clone(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	users := identity.New(s)
	u, err := users.Create(ctx, "root", "fixture-hash", "Root", true)
	if err != nil {
		t.Fatal(err)
	}
	v, err := users.Create(ctx, "member", "fixture-hash", "Member", false)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.New(s)
	rt, err := tokens.Issue(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	mt, err := tokens.Issue(ctx, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(s)
	registry := supervisor.NewSQLiteRegistry(s.Reader, s.Writer)
	server := httptest.NewUnstartedServer(nil)
	m, err := supervisor.New(supervisor.Config{PluginsHome: filepath.Join(dir, "plugins-home"), DataDir: dir, HostAPI: "http://" + server.Listener.Addr().String() + "/api/v1/plugin-host"}, registry, supervisor.Dependencies{Environ: func() []string {
		return append(os.Environ(), "OTTO_PLUGIN_HTTP_TEST_CHILD=1", "OTTO_API_TOKEN=", "OTTO_TP_DAEMON_TOKEN=", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_PARAMETERS="+gitcmd.HardenedGitConfig)
	}, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	secretStore := secrets.NewFileStore(filepath.Join(dir, "secrets"))
	if err := secretStore.Put("jira-secret", "test-jira-secret"); err != nil {
		t.Fatal(err)
	}
	host := NewSQLHost(s, secretStore, nil)
	h, err := New(Options{Manager: m, Tokens: tokens, Grants: grants, Store: s, Host: host, Audit: func(context.Context, AuditEntry) {}})
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = h
	server.Start()
	t.Cleanup(server.Close)
	f := &fixture{s, m, server, u.ID, v.ID, rt, mt, tokens, h, grants}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Fixture',?,?)`, []any{dir, now}},
		{`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','Fixture repo',?,?)`, []any{dir, now}},
		{`INSERT INTO issue_accounts(id,user_id,provider,label,username,token_ref,api_base_url,created_at) VALUES('jira',?,'jira','Jira','fixture@example.test','jira-secret','https://fixture.atlassian.net',?)`, []any{u.ID, now}},
	} {
		if _, err = s.Writer.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return f
}
func (f *fixture) request(t *testing.T, method, path, token string, body []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, f.server.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res
}
func read(t *testing.T, res *http.Response) []byte {
	t.Helper()
	b, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func (f *fixture) installChild(t *testing.T) protocol.Record {
	t.Helper()
	src := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"slug": "fixture", "name": "Go Fixture", "exec": []string{binary, "-test.run=^TestPluginChild$"}, "ui": "ui"})
	if err = os.WriteFile(filepath.Join(src, "otto-plugin.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(src, "ui"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, "ui", "index.html"), []byte("<!doctype html><title>Go plugin fixture</title>"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := f.manager.Install(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Reexec is an actual isolated Go process and real loopback HTTP server. It
// reads only supervisor-provided environment and calls the real host API.
func TestPluginChild(t *testing.T) {
	if os.Getenv("OTTO_PLUGIN_HTTP_TEST_CHILD") != "1" || os.Getenv("OTTO_PLUGIN_SLUG") != "fixture" {
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"ok":true}`) })
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Not-Forwarded", "private")
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(map[string]any{"method": r.Method, "query": r.URL.RawQuery, "body": string(body), "user": r.Header.Get("X-Otto-User"), "name": r.Header.Get("X-Otto-User-Name"), "authorization": r.Header.Get("Authorization")})
	})
	mux.HandleFunc("/host-repos", func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequest("GET", os.Getenv("OTTO_HOST_API")+"/repos", nil)
		req.Header.Set("Authorization", "Bearer "+os.Getenv("OTTO_PLUGIN_TOKEN"))
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			http.Error(w, e.Error(), 502)
			return
		}
		defer res.Body.Close()
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
	})
	mux.HandleFunc("/oversized", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(protocol.ResponseBodyLimit+1))
		w.WriteHeader(200)
	})
	mux.HandleFunc("/partial", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(200)
		_, _ = io.WriteString(w, "partial")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("/hung", func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	mux.HandleFunc("/exit", func(w http.ResponseWriter, r *http.Request) {
		go func() { time.Sleep(10 * time.Millisecond); os.Exit(7) }()
		w.WriteHeader(204)
	})
	listener, e := net.Listen("tcp4", "127.0.0.1:"+os.Getenv("OTTO_PLUGIN_PORT"))
	if e != nil {
		os.Exit(3)
	}
	if e = http.Serve(listener, mux); e != nil {
		os.Exit(4)
	}
	os.Exit(0)
}

func TestRealProcessProxyIdentityRBACAndCrash(t *testing.T) {
	f := newFixture(t)
	p := f.installChild(t)
	if res := f.request(t, "POST", "/api/v1/plugin-admin/fixture/enable", f.memberToken, nil); res.StatusCode != 403 {
		t.Fatal(res.StatusCode)
	}
	if res := f.request(t, "POST", "/api/v1/plugin-admin/fixture/enable", f.rootToken, nil); res.StatusCode != 200 {
		t.Fatal(res.StatusCode, string(read(t, res)))
	}
	if res := f.request(t, "GET", "/api/v1/plugins/fixture/echo", "", nil); res.StatusCode != 401 {
		t.Fatal(res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/v1/plugins/fixture/echo", f.memberToken, nil); res.StatusCode != 403 {
		t.Fatal(res.StatusCode)
	}
	if err := f.grants.SetPluginGrants(context.Background(), f.member, []access.PluginGrant{{Plugin: "fixture", Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	res := f.request(t, "GET", "/api/v1/plugins/fixture/echo?x=a%20b", f.memberToken, nil)
	if res.StatusCode != 201 {
		t.Fatal(res.StatusCode, string(read(t, res)))
	}
	var data map[string]any
	if err := json.Unmarshal(read(t, res), &data); err != nil {
		t.Fatal(err)
	}
	if data["user"] != f.member || data["name"] != "Member" || data["query"] != "x=a%20b" || data["authorization"] != "" || res.Header.Get("X-Not-Forwarded") != "" {
		t.Fatalf("proxy contract %#v %#v", data, res.Header)
	}
	if res = f.request(t, "HEAD", "/api/v1/plugins/fixture/echo", f.memberToken, nil); res.StatusCode != 403 {
		t.Fatal("HEAD must require edit", res.StatusCode)
	}
	if res = f.request(t, "GET", "/api/v1/plugins/fixture/host-repos", f.memberToken, nil); res.StatusCode != 200 || !bytes.Contains(read(t, res), []byte("Fixture repo")) {
		t.Fatal("sidecar host roundtrip failed", res.StatusCode)
	}
	if res = f.request(t, "GET", "/api/v1/plugins/fixture/oversized", f.rootToken, nil); res.StatusCode != 502 {
		t.Fatal("oversize", res.StatusCode)
	}
	res = f.request(t, "POST", "/api/v1/plugins/fixture/echo?raw=1", f.rootToken, []byte("body"))
	if res.StatusCode != 201 || !bytes.Contains(read(t, res), []byte(`"body":"body"`)) {
		t.Fatal("request body lost")
	}
	f.request(t, "POST", "/api/v1/plugins/fixture/exit", f.rootToken, nil)
	deadline := time.Now().Add(3 * time.Second)
	for {
		res = f.request(t, "GET", "/api/v1/plugins/fixture/echo", f.rootToken, nil)
		if res.StatusCode == 502 {
			if running, _ := f.manager.Runtime("fixture"); !running {
				break
			}
		}
		res.Body.Close()
		if time.Now().After(deadline) {
			t.Fatal("dead child port still published")
		}
		time.Sleep(10 * time.Millisecond)
	}
	res = f.request(t, "GET", "/api/v1/plugins", f.rootToken, nil)
	if !bytes.Contains(read(t, res), []byte(`"running":false`)) {
		t.Fatal("crashed runtime not exposed in nav")
	}
	res = f.request(t, "GET", "/api/v1/plugin-host/repos", p.Token, nil)
	if res.StatusCode != 200 {
		t.Fatal("crash should not revoke enabled token", res.StatusCode)
	}

}

func TestHostBearerRevocationAssetsAndManagement(t *testing.T) {
	f := newFixture(t)
	p := f.installChild(t)
	if res := f.request(t, "GET", "/api/v1/plugin-host/repos", p.Token, nil); res.StatusCode != 401 {
		t.Fatal("disabled host token accepted")
	}
	if _, err := f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/plugin-host/repos", "/api/v1/plugin-host/jira/accounts", "/api/v1/plugin-host/jira/credentials?account=jira"} {
		res := f.request(t, "GET", path, p.Token, nil)
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode, string(read(t, res)))
		}
	}
	res := f.request(t, "GET", "/api/v1/plugin-host/jira/credentials?account=jira", p.Token, nil)
	if !bytes.Contains(read(t, res), []byte("test-jira-secret")) {
		t.Fatal("did not resolve secret reference")
	}
	for _, path := range []string{"/plugins/fixture/ui", "/plugins/fixture/ui/", "/plugins/fixture/ui/index.html"} {
		res := f.request(t, "GET", path, "", nil)
		if res.StatusCode != 200 || res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal(path, res.StatusCode)
		}
	}
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("private"), 0600)
	if err := os.Symlink(outside, filepath.Join(p.Source, "ui", "escape")); err != nil {
		t.Fatal(err)
	}
	if res := f.request(t, "GET", "/plugins/fixture/ui/escape", "", nil); res.StatusCode != 403 {
		t.Fatal("escaped asset", res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/v1/plugin-admin", f.rootToken, nil); res.StatusCode != 200 || bytes.Contains(read(t, res), []byte(p.Token)) {
		t.Fatal("admin leaked token")
	}
	if res := f.request(t, "POST", "/api/v1/plugin-admin/fixture/disable", f.rootToken, nil); res.StatusCode != 204 {
		t.Fatal(res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/v1/plugin-host/repos", p.Token, nil); res.StatusCode != 401 {
		t.Fatal("disabled bearer retained")
	}
	if res := f.request(t, "GET", "/plugins/fixture/ui/", "", nil); res.StatusCode != 404 {
		t.Fatal("disabled assets exposed")
	}
	if res := f.request(t, "DELETE", "/api/v1/plugin-admin/fixture", f.rootToken, nil); res.StatusCode != 204 {
		t.Fatal(res.StatusCode)
	}
	if _, err := os.Stat(p.Source); err != nil {
		t.Fatal("remove deleted files")
	}
}

func TestHostAgentErrorsAreNotSuccess(t *testing.T) {
	f := newFixture(t)
	p := f.installChild(t)
	if _, err := f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body   string
		status int
	}{{`{"prompt":"test","provider":"unknown"}`, 400}, {`{"prompt":"test","provider":"claude"}`, 500}, {`{}`, 422}} {
		res := f.request(t, "POST", "/api/v1/plugin-host/agents/run", p.Token, []byte(tc.body))
		if res.StatusCode != tc.status {
			t.Fatalf("%s: %d %s", tc.body, res.StatusCode, read(t, res))
		}
	}
}

func TestShippedNodeCompatibility(t *testing.T) {
	f := newFixture(t)
	source := filepath.Join("..", "..", "..", "examples", "plugins", "team-performance")
	p, err := f.manager.Install(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/health", "/config", "/accounts", "/repos"} {
		res := f.request(t, "GET", "/api/v1/plugins/team-performance"+path, f.rootToken, nil)
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode, string(read(t, res)))
		}
	}
	res := f.request(t, "GET", "/api/v1/plugins/team-performance/repos", f.rootToken, nil)
	if !bytes.Contains(read(t, res), []byte("Fixture repo")) {
		t.Fatal("Node host callback failed")
	}
}

func TestShippedRustCompatibility(t *testing.T) {
	binary := os.Getenv("OTTO_DORA_PLUGIN_BIN")
	if binary == "" {
		t.Fatal("build the preserved DORA package into a throwaway target and set OTTO_DORA_PLUGIN_BIN; no installed plugin is allowed")
	}
	f := newFixture(t)
	p, err := f.manager.Install(context.Background(), filepath.Join("..", "..", "..", "examples", "plugins", "dora-metrics"))
	if err != nil {
		t.Fatal(err)
	}
	p.Exec = []string{binary}
	if _, err = f.manager.Registry().Upsert(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if _, err = f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/health", "/config", "/repos"} {
		res := f.request(t, "GET", "/api/v1/plugins/dora-metrics"+path, f.rootToken, nil)
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode, string(read(t, res)))
		}
	}
	res := f.request(t, "PUT", "/api/v1/plugins/dora-metrics/config", f.rootToken, []byte(`{"deploy_tag_pattern":"fixture","scan_depth":100}`))
	if res.StatusCode != 200 || !bytes.Contains(read(t, res), []byte("fixture")) {
		t.Fatal("Rust config roundtrip failed", res.StatusCode)
	}

	var repoPath string
	if err := f.store.Reader.QueryRow(`SELECT path FROM repos WHERE id='repo'`).Scan(&repoPath); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "develop"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "fixture initial"}, {"tag", "fixture-deploy"}} {
		cmd := gitcmd.HardenedCommand(context.Background(), args...)
		gitcmd.TestHermetic(cmd)
		cmd.Dir = repoPath
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("private git fixture: %v %s", err, out)
		}
	}
	res = f.request(t, "GET", "/api/v1/plugins/dora-metrics/metrics?repo=repo&days=30", f.rootToken, nil)
	if res.StatusCode != 200 {
		t.Fatal("real Rust metric computation", res.StatusCode, string(read(t, res)))
	}
	var metrics map[string]json.RawMessage
	if err := json.Unmarshal(read(t, res), &metrics); err != nil {
		t.Fatal(err)
	}
	var deployments []map[string]any
	if err := json.Unmarshal(metrics["deployments"], &deployments); err != nil || len(deployments) != 1 {
		t.Fatal("deployment tag not computed from private git repo", err, string(metrics["deployments"]))
	}
}

func TestManagementInstallExtractionAndAudit(t *testing.T) {
	f := newFixture(t)
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "otto-plugin.json"), []byte(`{"slug":"headless","name":"Headless","exec":["unused-fixture"]}`), 0600)
	body, _ := json.Marshal(map[string]string{"source": src})
	res := f.request(t, "POST", "/api/v1/plugin-admin/install", f.rootToken, body)
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode, string(read(t, res)))
	}
	if res = f.request(t, "POST", "/api/v1/plugin-admin/install", f.rootToken, []byte(`{}`)); res.StatusCode != 422 {
		t.Fatal("missing source", res.StatusCode)
	}
	if res = f.request(t, "GET", "/api/v1/plugins", f.memberToken, nil); res.StatusCode != 200 || strings.TrimSpace(string(read(t, res))) != "[]" {
		t.Fatal("disabled plugin listed")
	}
}

func TestGoExampleCompatibility(t *testing.T) {
	binary := os.Getenv("OTTO_GO_PLUGIN_BIN")
	if binary == "" {
		t.Fatal("build examples/plugins/go-compat-fixture into a throwaway binary and set OTTO_GO_PLUGIN_BIN")
	}
	f := newFixture(t)
	p, err := f.manager.Install(context.Background(), filepath.Join("..", "..", "..", "examples", "plugins", "go-compat-fixture"))
	if err != nil {
		t.Fatal(err)
	}
	p.Exec = []string{binary}
	if _, err = f.manager.Registry().Upsert(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if _, err = f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/health", "/identity", "/host/repos"} {
		res := f.request(t, "GET", "/api/v1/plugins/go-compat-fixture"+path, f.rootToken, nil)
		if res.StatusCode != 200 {
			t.Fatal(path, res.StatusCode, string(read(t, res)))
		}
	}
	res := f.request(t, "PUT", "/api/v1/plugins/go-compat-fixture/state", f.rootToken, []byte(`{"persisted":"yes"}`))
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	if err = f.manager.Disable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	if _, err = f.manager.Enable(context.Background(), p.Slug); err != nil {
		t.Fatal(err)
	}
	res = f.request(t, "GET", "/api/v1/plugins/go-compat-fixture/state", f.rootToken, nil)
	if !bytes.Contains(read(t, res), []byte(`"persisted":"yes"`)) {
		t.Fatal("Go state did not survive restart")
	}
}
