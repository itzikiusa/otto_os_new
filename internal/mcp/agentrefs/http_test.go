package agentrefs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/mcp/selfcall"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/sessionsrepo"
	"otto/internal/sourcehttp"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type refFixture struct {
	store     *state.Store
	authority *auth.Repo
	cache     *selfcall.Cache
	service   *Service
	server    *httptest.Server
	mu        sync.Mutex
	requests  []string
	fail      map[string]int
}

func newRefFixture(t *testing.T) *refFixture {
	t.Helper()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "refs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, query := range []string{
		`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','synthetic','U',0,'2026-01-01T00:00:00Z')`,
		`INSERT INTO workspaces(id,name,root_path,archived,created_at) VALUES('a','Alpha','/outside',0,'2026-01-01T00:00:00Z'),('b','Beta','/outside2',0,'2026-01-01T00:00:00Z'),('gone','Archived','/outside3',1,'2026-01-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('a','u','editor'),('b','u','viewer'),('gone','u','editor')`,
		`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('agent','b','agent','shell','Fixture','idle','/outside2','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
	} {
		if _, err := store.Writer.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	authority := auth.New(store)
	cache, err := selfcall.New(ctx, selfcall.Options{Store: store, Auth: authority})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cache.Close)
	fixture := &refFixture{store: store, authority: authority, cache: cache, fail: map[string]int{}}
	roles := access.NewRoleChecker(store)
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential, err := authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if err != nil {
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.Header.Get("X-Otto-Agent") != "mcp-outward" {
			t.Error("source agent attribution missing")
		}
		fixture.mu.Lock()
		fixture.requests = append(fixture.requests, r.URL.RequestURI())
		status := fixture.fail[r.URL.Path]
		fixture.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, `{"message":"forbidden: synthetic source gate"}`)
			return
		}
		if r.URL.Path == "/api/v1/workspaces" {
			io.WriteString(w, `[{"id":"a","name":"Alpha"},{"id":"b","name":"Beta"},{"id":"gone","name":"Archived","archived":true}]`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/workspaces/") {
			parts := strings.Split(r.URL.Path, "/")
			ws := parts[4]
			if err := roles.Check(r.Context(), credential.EffectiveUser, ws, auth.Viewer); err != nil {
				w.WriteHeader(403)
				io.WriteString(w, `{"message":"forbidden: not readable"}`)
				return
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/workflows"):
				if ws == "b" {
					io.WriteString(w, `[{"id":"shared","name":"Shared","workspace_id":"b"},{"id":"B","name":"Nightly","workspace_id":"b"}]`)
				} else {
					io.WriteString(w, `[{"id":"shared","name":"Shared","workspace_id":"a"},{"id":"A","name":"nightly","workspace_id":"a"}]`)
				}
			case strings.HasSuffix(r.URL.Path, "/vault/vaults"):
				io.WriteString(w, `[{"id":1,"name":"Global Docs"}]`)
			default:
				http.Error(w, "actual fixture route absent", 404)
			}
			return
		}
		if r.URL.Path == "/api/v1/issue/accounts" {
			io.WriteString(w, `[{"id":"issue","label":"Corporate"}]`)
			return
		}
		http.Error(w, "actual fixture route absent", 404)
	}))
	t.Cleanup(fixture.server.Close)
	pool, err := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.CloseIdleConnections)
	client := &http.Client{Transport: pool, CheckRedirect: netguard.SourceRedirectPolicy}
	fixture.service, err = NewService(Options{Cache: cache, Client: client, BaseURL: fixture.server.URL, Sessions: sessionsrepo.New(store)})
	if err != nil {
		t.Fatal(err)
	}
	return fixture
}
func (f *refFixture) context() auth.Context { return auth.Context{EffectiveUser: authUser("u")} }
func TestActualDirectoryReadsRoleGatedWorkspacesPreferThenDeduplicates(t *testing.T) {
	f := newRefFixture(t)
	value, err := f.service.Directory(context.Background(), f.context(), mustKind(t, "workflow"), nil, pointer("b"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := orderedjson.Marshal(value)
	if strings.Contains(string(raw), "Archived") || !strings.Contains(string(raw), `"workspace_count":2`) || !strings.Contains(string(raw), `"current_workspace_id":"b"`) {
		t.Fatal("source directory scope/annotation changed")
	}
	items := field(value, "items").([]any)
	if len(items) != 3 || stringField(items[0], "id") != "shared" || stringField(items[0], "workspace_id") != "b" || stringField(items[1], "id") != "B" || stringField(items[2], "id") != "A" {
		t.Fatal("source preferred-first/dedup order changed")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Join(f.requests, ",") != "/api/v1/workspaces,/api/v1/workspaces/b/workflows,/api/v1/workspaces/a/workflows" {
		t.Fatal("actual source GET sequence changed", f.requests)
	}
}
func TestActualDirectoryPartialFailureAndAllFailedErrorClass(t *testing.T) {
	f := newRefFixture(t)
	f.mu.Lock()
	f.fail["/api/v1/workspaces/a/workflows"] = 403
	f.mu.Unlock()
	value, err := f.service.Directory(context.Background(), f.context(), mustKind(t, "workflow"), nil, nil)
	if err != nil || len(field(value, "items").([]any)) != 2 {
		t.Fatal("source successful alternate read lost", err)
	}
	f.mu.Lock()
	f.fail["/api/v1/workspaces/b/workflows"] = 404
	f.mu.Unlock()
	_, err = f.service.Directory(context.Background(), f.context(), mustKind(t, "workflow"), nil, nil)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Forbidden || problem.Detail != "synthetic source gate" {
		t.Fatal("all-failed directory fabricated empty success or lost first class", err)
	}
}
func TestActualLibraryStopsAfterFirstSuccessAndPinConstrainsWorkspaceKinds(t *testing.T) {
	f := newRefFixture(t)
	value, err := f.service.Directory(context.Background(), f.context(), mustKind(t, "vault"), nil, pointer("b"))
	if err != nil || len(field(value, "items").([]any)) != 1 {
		t.Fatal(err)
	}
	f.mu.Lock()
	if strings.Join(f.requests, ",") != "/api/v1/workspaces,/api/v1/workspaces/b/vault/vaults" {
		t.Error("library queried every workspace")
	}
	f.requests = nil
	f.mu.Unlock()
	credential := f.context()
	credential.MCPScope = &auth.MCPScope{WorkspaceID: pointer("a"), AllowWrites: true}
	value, err = f.service.Directory(context.Background(), credential, mustKind(t, "workflow"), nil, pointer("b"))
	if err != nil {
		t.Fatal(err)
	}
	items := field(value, "items").([]any)
	if len(items) != 2 || stringField(items[0], "workspace_id") != "a" {
		t.Fatal("source token workspace pin lost")
	}
	_, _, err = f.service.Resolve(context.Background(), credential, mustKind(t, "workflow"), "workflow_id", pointer("A"), pointer("b"), nil)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Forbidden || problem.Detail != "this token is scoped to workspace 'a'" {
		t.Fatal("source pre-resolution pin check changed", err)
	}
}
func TestActualResolveSoleAccountAmbiguityAndCallerSessionPreference(t *testing.T) {
	f := newRefFixture(t)
	candidate, by, err := f.service.Resolve(context.Background(), f.context(), mustKind(t, "issue_account"), "account_id", nil, nil, nil)
	if err != nil || candidate.ID != "issue" || by.Kind != BySole {
		t.Fatal("source sole account resolution", err)
	}
	_, _, err = f.service.Resolve(context.Background(), f.context(), mustKind(t, "workflow"), "workflow_id", pointer("nightly"), nil, nil)
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != core.Conflict {
		t.Fatal("source ambiguous name became arbitrary candidate", err)
	}
	credential := f.context()
	credential.ManagedSessionID = pointer("agent")
	current := f.service.CallerSessionWorkspace(context.Background(), credential)
	if current == nil || *current != "b" {
		t.Fatal("actual persisted session workspace missing")
	}
	candidate, _, err = f.service.Resolve(context.Background(), credential, mustKind(t, "workflow"), "workflow_id", pointer("nightly"), nil, current)
	if err != nil || candidate.ID != "B" {
		t.Fatal("source current workspace preference", err)
	}
}
func TestSourceReferenceBodyReadFailureQuirkAndHTTPRestrictions(t *testing.T) {
	f := newRefFixture(t)
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, "[]")
	}))
	defer broken.Close()
	service, err := NewService(Options{Cache: f.cache, Client: broken.Client(), BaseURL: broken.URL, Sessions: sessionsrepo.New(f.store)})
	if err != nil {
		t.Fatal(err)
	}
	caller, err := service.Open(context.Background(), f.context())
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Close()
	value, err := caller.Get(context.Background(), "/api/v1/workspaces")
	if err != nil {
		t.Fatal("source refs intentionally swallows failed body read", err)
	}
	raw, _ := orderedjson.Marshal(value)
	if string(raw) != `{"ok":true}` {
		t.Fatal("source refs body-error quirk changed")
	}
	for _, credential := range []auth.Context{{MCPOnly: true}, {Scope: &auth.SessionScope{SessionID: "s"}}} {
		var problem core.Error
		if err := RejectRestricted(credential); !errors.As(err, &problem) || problem.Kind != core.Forbidden {
			t.Fatal("source public discovery restrictions lost")
		}
	}
}

func authUser(id string) identity.User { return identity.User{ID: id} }

func TestReferenceHTTPDaemonCancellationUnblocksTokenLeaseDrain(t *testing.T) {
	f := newRefFixture(t)
	entered := make(chan struct{})
	left := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
			close(left)
		case <-time.After(2 * time.Second):
			t.Error("private GET peer did not observe daemon cancellation")
		}
	}))
	defer server.Close()
	service, err := NewService(Options{Cache: f.cache, Client: server.Client(), BaseURL: server.URL, Sessions: sessionsrepo.New(f.store)})
	if err != nil {
		t.Fatal(err)
	}
	requester, err := service.Open(context.Background(), f.context())
	if err != nil {
		t.Fatal(err)
	}
	defer requester.Close()
	token := requester.lease.Token()
	result := make(chan error, 1)
	go func() { _, err := requester.Get(context.Background(), "/api/v1/workspaces"); result <- err }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("reference GET did not start")
	}
	closed := make(chan struct{})
	go func() { f.cache.Close(); close(closed) }()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("pre-header canceled reference GET became success")
		}
	case <-time.After(time.Second):
		t.Fatal("daemon cancellation did not interrupt reference HTTP")
	}
	select {
	case <-closed:
		t.Fatal("daemon revoked before reference caller released its held lease")
	default:
	}
	if _, err := f.authority.Authenticate(context.Background(), token); err != nil {
		t.Fatal("held refs authority revoked before caller release")
	}
	requester.Close()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("cache drain stuck after reference close")
	}
	if _, err := f.authority.Authenticate(context.Background(), token); err == nil {
		t.Fatal("drained refs authority remained valid after cache shutdown")
	}
	select {
	case <-left:
	case <-time.After(time.Second):
		t.Fatal("actual peer did not observe request cancellation")
	}
	if _, err := requester.Get(context.Background(), "/api/v1/workspaces"); err == nil {
		t.Fatal("closed reference caller admitted work")
	}
}
