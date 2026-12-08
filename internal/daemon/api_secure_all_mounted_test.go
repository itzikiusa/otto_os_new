package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIntegratedAPISecureAllMissingMount(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	p := "/api/v1/workspaces/" + ws + "/api-client/secure-all"
	status(t, call(t, f.app.handler, "POST", p, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", p, "", token, nil)
	status(t, w, 200)
	if w.Body.String() != `{"env_keys_secured":0,"requests_secured":0}` {
		t.Fatal(w.Body.String())
	}
}
func TestIntegratedAPISecureAllMovesLegacyRowsAndPublishesOnlyChangedKinds(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	repo := apiclient.NewRepository(f.store)
	req, e := repo.SaveRequest(ctx, ws, "", apiclient.UpsertRequest{Name: "Legacy", Method: "GET", URL: "https://api.test/x", Headers: []any{}, Query: []any{}, BodyMode: "none", Auth: map[string]any{"type": "bearer", "token": "tk-1"}, Extras: map[string]any{"v": json.Number("1"), "owned": "unchanged"}})
	if e != nil {
		t.Fatal(e)
	}
	env, e := repo.SaveEnvironment(ctx, ws, "", apiclient.UpsertEnvironment{Name: "prod", Variables: map[string]any{"base": "https://x", "api_token": "sekret"}}, f.options.Secrets)
	if e != nil {
		t.Fatal(e)
	}
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	p := "/api/v1/workspaces/" + ws + "/api-client/secure-all"
	w := call(t, f.app.handler, "POST", p, `["ignored body"]`, token, nil)
	status(t, w, 200)
	if w.Body.String() != `{"env_keys_secured":1,"requests_secured":1}` {
		t.Fatal(w.Body.String())
	}
	after, e := repo.GetRequest(ctx, ws, req.ID)
	if e != nil {
		t.Fatal(e)
	}
	ref, ok := apiclient.MarkerRef(after.Auth.(map[string]any)["token"])
	if !ok || ref != apiclient.RequestSecretRef(req.ID) {
		t.Fatal(after.Auth)
	}
	blob, ok, e := f.options.Secrets.Get(ref)
	if e != nil || !ok || !strings.Contains(blob, "tk-1") {
		t.Fatal("request secret missing", e)
	}
	raw, _ := json.Marshal(after)
	if strings.Contains(string(raw), "tk-1") {
		t.Fatal("row contains plaintext")
	}
	if after.Name != req.Name || after.URL != req.URL || after.Position != req.Position || apiSecureAllJSONText(after.Extras) != apiSecureAllJSONText(req.Extras) {
		t.Fatal("nonsecret fields changed", after)
	}
	ea, e := repo.GetEnvironment(ctx, ws, env.ID)
	if e != nil || len(ea.SecretKeys) != 1 || ea.SecretKeys[0] != "api_token" {
		t.Fatal(ea, e)
	}
	vars := ea.Variables.(map[string]any)
	if _, ok := vars["api_token"]; ok || vars["base"] != "https://x" {
		t.Fatal(vars)
	}
	eb, ok, e := f.options.Secrets.Get(apiclient.EnvironmentSecretRef(env.ID))
	if e != nil || !ok || !strings.Contains(eb, "sekret") {
		t.Fatal("environment secret missing", e)
	}
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		ev, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		v, ok := ev.(events.ApiClientChanged)
		if !ok || v.ID != nil || v.Deleted || v.WorkspaceID != ws {
			t.Fatal(ev)
		}
		seen[v.Kind] = true
	}
	if !seen["request"] || !seen["environment"] {
		t.Fatal(seen)
	}
	w = call(t, f.app.handler, "POST", p, "", token, nil)
	status(t, w, 200)
	if w.Body.String() != `{"env_keys_secured":0,"requests_secured":0}` {
		t.Fatal(w.Body.String())
	}
	if ev, e := sub.TryRecv(); e == nil {
		t.Fatal("idempotent sweep published", ev)
	}
	doc := apiclient.CollectionToOpenAPI(apiclient.Collection{ID: "c", Name: "owned"}, []apiclient.Request{after})
	if strings.Contains(apiSecureAllJSONText(doc), "tk-1") {
		t.Fatal("export contains plaintext")
	}
}
func apiSecureAllJSONText(v any) string { b, _ := json.Marshal(v); return string(b) }
func TestIntegratedAPISecureAllAuthorityExtractionAndIgnoredBody(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	u, ut := seedAccount(t, f, "secure-all-editor", false)
	if e := workspaces.New(f.store).SetMember(ctx, ws, u.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	p := "/api/v1/workspaces/" + ws + "/api-client/secure-all"
	status(t, call(t, f.app.handler, "POST", p, "", ut, nil), 403)
	if e := f.app.grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", p, `not-json`, ut, nil), 200)
	if e := workspaces.New(f.store).SetMember(ctx, ws, u.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", p, "", ut, nil), 403)
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, u.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", p, "", mcp, nil), 403)
	sp := "/api/v1/workspaces/scratch/api-client/secure-all"
	status(t, call(t, f.app.handler, "POST", sp, "", "", nil), 401)
	status(t, call(t, f.app.handler, "POST", sp, "", mcp, nil), 404)
	status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", p, "", token, nil), 405)
	w := call(t, f.app.handler, "HEAD", p, "", token, nil)
	status(t, w, 405)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD body")
	}
	invalid := "/api/v1/workspaces/%FF/api-client/secure-all"
	status(t, call(t, f.app.handler, "POST", invalid, "", "", nil), 401)
	w = call(t, f.app.handler, "POST", invalid, "", token, nil)
	status(t, w, 400)
	if w.Body.String() != "Invalid URL: Invalid UTF-8 in `wid`" {
		t.Fatal(w.Body.String())
	}
}
func TestIntegratedAPISecureAllCloseJoinsOriginalResponse(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	w := &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})}
	done := make(chan struct{})
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/api-client/secure-all", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+token)
	body := newUsageStalledBody()
	req.Body = body
	go func() { defer close(done); f.app.handler.ServeHTTP(w, req) }()
	defer func() { w.SetWriteDeadline(time.Now()); <-done }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("not writing")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close blocked")
	}
	select {
	case <-done:
	default:
		t.Fatal("handler outlived Close")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("body callback outlived Close")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", req.URL.String(), "", token, nil), 503)
}

type apiSecureAllSecretReadGate struct {
	secrets.SecretStore
	entered, release chan struct{}
	once             sync.Once
	armed            atomic.Bool
	puts             atomic.Int32
}

func (s *apiSecureAllSecretReadGate) Get(k string) (string, bool, error) {
	if s.armed.Load() && strings.HasPrefix(k, "otto.api.request.") {
		s.once.Do(func() { close(s.entered); <-s.release })
	}
	return s.SecretStore.Get(k)
}
func (s *apiSecureAllSecretReadGate) Put(k, v string) error {
	if s.armed.Load() && strings.HasPrefix(k, "otto.api.request.") {
		s.puts.Add(1)
	}
	return s.SecretStore.Put(k, v)
}
func TestIntegratedAPISecureAllCloseJoinsSynchronousSecretReadWithoutLateWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	gate := &apiSecureAllSecretReadGate{SecretStore: secrets.NewFileStore(t.TempDir()), entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(gate.release) }) }
	defer release()
	o := privateFixtureFacts(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = gate
	o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	o.Usage = privateUsageAdapters(o.Home)
	app, e := newApplication(ctx, store, o)
	if e != nil {
		store.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { release(); app.Close(); store.Close() })
	f := &bootFixture{app, store, o}
	u, token := seedAccount(t, f, "secure-all-close", true)
	ws, e := workspaces.New(store).Create(ctx, "private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	repo := apiclient.NewRepository(store)
	q, e := repo.SaveRequest(ctx, ws.ID, "", apiclient.UpsertRequest{Name: "legacy", Method: "GET", URL: "https://never-contact.invalid", Auth: map[string]any{"type": "bearer", "token": "private-not-migrated"}})
	if e != nil {
		t.Fatal(e)
	}
	gate.armed.Store(true)
	p := "/api/v1/workspaces/" + ws.ID + "/api-client/secure-all"
	req := httptest.NewRequest("POST", p, nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+token)
	body := newUsageStalledBody()
	req.Body = body
	handled := make(chan struct{})
	go func() { defer close(handled); app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("real sweep did not reach fake secret read")
	}
	closed := make(chan struct{})
	go func() { app.Close(); close(closed) }()
	select {
	case <-body.closed:
	case <-time.After(time.Second):
		t.Fatal("owned request context/body not cancelled")
	}
	select {
	case <-closed:
		t.Fatal("Close detached an in-flight secret read")
	default:
	}
	if e = store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed during read", e)
	}
	release()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close failed to join released secret callback")
	}
	select {
	case <-handled:
	default:
		t.Fatal("Close returned before handler")
	}
	if gate.puts.Load() != 0 {
		t.Fatal("sweep wrote secret after cancellation")
	}
	after, e := repo.GetRequest(ctx, ws.ID, q.ID)
	if e != nil || after.Auth.(map[string]any)["token"] != "private-not-migrated" {
		t.Fatal(after, e)
	}
	status(t, call(t, app.handler, "POST", p, "", token, nil), 503)
}
