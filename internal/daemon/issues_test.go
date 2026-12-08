package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/hostguard"
	"otto/internal/issues"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type composedIssuesFixture struct {
	boot    *bootFixture
	runtime *issuesRuntime
	handler http.Handler
	token   string
	secrets secrets.SecretStore
}

func newComposedIssuesFixture(t *testing.T) *composedIssuesFixture {
	t.Helper()
	home := t.TempDir()
	secretStore := secrets.NewFileStore(filepath.Join(home, "private-issues-secrets"))
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secretStore
		o.SQLWorkerPath = databaseWorkerFixture(t)
	})
	_, token := seedAccount(t, f, "private-issues-root", true)
	runtime, err := composeIssues(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	options := f.options.HostOptions
	options.Settings = decodedSettings{repo: settings.New(f.store)}
	guard := hostguard.New(options)
	return &composedIssuesFixture{f, runtime, guard.CORS(guard.Middleware(dispatchIssues(f.app.handler, runtime))), token, secretStore}
}
func (f *composedIssuesFixture) create(t *testing.T, base string) issues.IssueAccount {
	t.Helper()
	body := fmt.Sprintf(`{"provider":"jira","label":"private fixture","email":"fixture@example.test","base_url":%q,"token":"synthetic-issues-secret"}`, base)
	w := call(t, f.handler, "POST", "/api/v1/issue/accounts", body, f.token, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "synthetic-issues-secret") || strings.Contains(w.Body.String(), "token_ref") {
		t.Fatal("account response exposed secret")
	}
	// The source public DTO omits token_ref. Decode only its public ID, then
	// load the complete private model from the actual repository.
	var result struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID == "" {
		t.Fatal("public account ID missing", err)
	}
	account, err := f.runtime.repo.GetAccount(context.Background(), result.ID)
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func TestDaemonIssuesConcreteAccountsSecretAndPrivateProvider(t *testing.T) {
	f := newComposedIssuesFixture(t)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		user, password, ok := r.BasicAuth()
		if !ok || user != "fixture@example.test" || password != "synthetic-issues-secret" {
			t.Error("stored credential not used by actual provider client")
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/rest/api/3/project/search":
			fmt.Fprint(w, `{"values":[{"id":"1","key":"PRIVATE","name":"Private fixture"}],"isLast":true}`)
		case "/wiki/rest/api/space":
			fmt.Fprint(w, `{"results":[{"key":"PRIVATE","name":"Private docs"}],"_links":{}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer peer.Close()
	status(t, call(t, f.handler, "GET", "/api/v1/issue/accounts", "", "", nil), 401)
	account := f.create(t, peer.URL)
	stored, err := f.runtime.repo.GetAccount(context.Background(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if value, ok, err := f.secrets.Get(stored.TokenRef); err != nil || !ok || value != "synthetic-issues-secret" {
		t.Fatal("actual opaque secret storage", ok, err)
	}
	for _, path := range []string{"/api/v1/issue/projects?account_id=" + account.ID, "/api/v1/issue/confluence/spaces?account_id=" + account.ID} {
		w := call(t, f.handler, "GET", path, "", f.token, nil)
		status(t, w, 200)
		if !strings.Contains(w.Body.String(), "PRIVATE") {
			t.Fatal(w.Body.String())
		}
	}
	w := call(t, f.handler, "HEAD", "/api/v1/issue/accounts", "", f.token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") == "0" {
		t.Fatal("HEAD lost source representation length", w.Header())
	}
	before := calls.Load()
	w = call(t, f.handler, "PATCH", "/api/v1/issue/accounts/"+account.ID, `{"base_url":"http://127.0.0.1:1"}`, f.token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "requires a new token") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.handler, "GET", "/api/v1/issue/%FF/PRIVATE-1", "", "", nil), 401)
	w = call(t, f.handler, "GET", "/api/v1/issue/%FF/PRIVATE-1", "", f.token, nil)
	status(t, w, 400)
	if w.Body.String() != "Invalid URL: Invalid UTF-8 in `account_id`" {
		t.Fatal(w.Body.String())
	}
	if calls.Load() != before {
		t.Fatal("rejected request contacted provider")
	}
	status(t, call(t, f.handler, "DELETE", "/api/v1/issue/accounts/"+account.ID, "", f.token, nil), 204)
	if rows, err := f.runtime.repo.ListAccounts(context.Background(), stored.UserID); err != nil || len(rows) != 0 {
		t.Fatal("deleted account retained", len(rows), err)
	}
	if _, ok, err := f.secrets.Get(stored.TokenRef); err != nil || ok {
		t.Fatal("deleted account secret retained", ok, err)
	}
}

func TestDaemonIssuesPreservesFeatureOwnershipAndManagedPolicy(t *testing.T) {
	f := newComposedIssuesFixture(t)
	account := f.create(t, "http://127.0.0.1:1")
	user, token := seedAccount(t, f.boot, "private-issues-reader", false)
	status(t, call(t, f.handler, "GET", "/api/v1/issue/accounts", "", token, nil), 403)
	if err := access.NewGrantsRepo(f.boot.store).SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Issues, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/issue/accounts", "", token, nil), 200)
	status(t, call(t, f.handler, "GET", "/api/v1/issue/"+account.ID+"/PRIVATE-1", "", token, nil), 403)
	status(t, call(t, f.handler, "POST", "/api/v1/issue/accounts", `{}`, token, nil), 403)
	root, err := auth.New(f.boot.store).Authenticate(context.Background(), f.token)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(f.boot.store).Create(context.Background(), "private managed issues", t.TempDir(), root.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "private readonly issues", CWD: workspace.RootPath, CreatedBy: root.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	managed, _, err := auth.New(f.boot.store).IssueSessionAPIToken(context.Background(), root.EffectiveUser.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/issue/accounts", "", managed, nil), 200)
	w := call(t, f.handler, "POST", "/api/v1/issue/accounts", `{}`, managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "this agent session is read-only") {
		t.Fatal(w.Body.String())
	}
	mcp, err := auth.New(f.boot.store).IssueMCPToken(context.Background(), root.EffectiveUser.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/issue/accounts", "", mcp, nil), 403)
}

func TestDaemonIssuesCloseCancelsAndJoinsProviderRequestBeforeBorrowedStore(t *testing.T) {
	f := newComposedIssuesFixture(t)
	started, peerDone := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(started); <-r.Context().Done(); close(peerDone) }))
	defer func() { peer.CloseClientConnections(); peer.Close() }()
	account := f.create(t, peer.URL)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		call(t, f.handler, "GET", "/api/v1/issue/projects?account_id="+account.ID, "", f.token, nil)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider request never started")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("issues Close did not join handler")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("issues handler survived Close")
	}
	select {
	case <-peerDone:
	case <-time.After(time.Second):
		t.Fatal("owned provider request survived Close")
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("issues Close closed borrowed store", err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/issue/accounts", "", f.token, nil), 503)
}

func TestDaemonIssuesCloseReleasesItsPrivateIdleClientPool(t *testing.T) {
	f := newComposedIssuesFixture(t)
	idle, closed := make(chan struct{}), make(chan struct{})
	var idleOnce, closedOnce sync.Once
	peer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"values":[],"isLast":true}`) }))
	peer.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateIdle {
			idleOnce.Do(func() { close(idle) })
		}
		if state == http.StateClosed {
			closedOnce.Do(func() { close(closed) })
		}
	}
	peer.Start()
	defer peer.Close()
	account := f.create(t, peer.URL)
	status(t, call(t, f.handler, "GET", "/api/v1/issue/projects?account_id="+account.ID, "", f.token, nil), 200)
	select {
	case <-idle:
	case <-time.After(2 * time.Second):
		t.Fatal("actual provider socket never became idle")
	}
	f.runtime.Close()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Issues runtime retained idle provider socket")
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
}
