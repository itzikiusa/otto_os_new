package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/memory"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMemoryHTTPHostActualOwnerAndSourceProductAxis(t *testing.T) {
	f := newProofHostFixture(t)
	r, e := composeMemoryHTTP(context.Background(), f.store, f.tokens, f.policy, f.memory)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if r.memory != f.memory || r.leaf == nil {
		t.Fatal("replaced actual shared Memory")
	}
	h := dispatchMemoryHTTP(http.NotFoundHandler(), r)
	base := "/api/v1/workspaces/" + f.workspace + "/memories"
	w := f.call(h, "POST", base, `{"scope":"workspace","kind":"fact","title":"actual","body":"actual source knowledge","source_kind":"manual"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var m memory.Memory
	if e = json.Unmarshal(w.Body.Bytes(), &m); e != nil {
		t.Fatal(e)
	}
	actual, e := f.memory.service.Get(context.Background(), f.workspace, m.ID)
	if e != nil || actual.Body != "actual source knowledge" {
		t.Fatal(actual, e)
	}
	actor, e := identity.New(f.store).Create(context.Background(), "memory-viewer", "private-hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec("INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,'viewer')", f.workspace, actor.ID); e != nil {
		t.Fatal(e)
	}
	if e = f.policy.grants.SetGrants(context.Background(), actor.ID, []access.Grant{{Feature: access.Product, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	a := auth.Context{EffectiveUser: actor}
	callActor := func(method, path, body string) *httptest.ResponseRecorder {
		req := f.request(method, path, body)
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, a))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{{"GET", base, "", 200}, {"HEAD", base, "", 403}, {"POST", "/api/v1/workspaces/" + f.workspace + "/memory/search", `{}`, 200}, {"POST", "/api/v1/workspaces/" + f.workspace + "/memory/recall", `{"story_id":"s"}`, 403}} {
		w = callActor(tc.method, tc.path, tc.body)
		if w.Code != tc.want || tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	if e = r.Close(); e != nil {
		t.Fatal(e)
	}
	if w = f.call(h, "GET", base, ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if _, e = f.memory.service.Get(context.Background(), f.workspace, m.ID); e != nil {
		t.Fatal("helper closed borrowed memory", e)
	}
}
func TestMemoryHTTPHostCredentialBranchesBeforeExtraction(t *testing.T) {
	f := newProofHostFixture(t)
	r, e := composeMemoryHTTP(context.Background(), f.store, f.tokens, f.policy, f.memory)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	actor, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	a := actor
	callActor := func(method, path, body string) *httptest.ResponseRecorder {
		req := f.request(method, path, body)
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, a))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	base := "/api/v1/workspaces/" + f.workspace + "/memories"
	a.MCPOnly = true
	w := callActor("POST", base, "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "mcp-restricted") {
		t.Fatal(w.Code, w.Body.String())
	}
	a.MCPOnly = false
	sid := "unreadable-session"
	a.ManagedSessionID = &sid
	w = callActor("POST", base, "{")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = callActor("POST", "/api/v1/workspaces/"+f.workspace+"/memory/search", `{}`)
	if w.Code != 200 {
		t.Fatal("source read-only search exception", w.Code, w.Body.String())
	}
	a.ManagedSessionID = nil
	a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
	w = callActor("GET", base, "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "email-OTP") {
		t.Fatal(w.Code, w.Body.String())
	}
	a.Scope.OTPPending = false
	w = callActor("GET", base, "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "single session") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestMemoryHTTPHostCloseInterruptsAcceptedBodyAndJoins(t *testing.T) {
	f := newProofHostFixture(t)
	r, e := composeMemoryHTTP(context.Background(), f.store, f.tokens, f.policy, f.memory)
	if e != nil {
		t.Fatal(e)
	}
	body := newUsageStalledBody()
	defer body.Close()
	req := f.request("POST", "/api/v1/workspaces/"+f.workspace+"/memories", "")
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); r.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no accepted body read")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("owner lost accepted body")
	}
	<-done
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}

type memoryReadBarrier struct {
	reader *strings.Reader
	done   chan struct{}
	once   sync.Once
}

func (b *memoryReadBarrier) Read(p []byte) (int, error) {
	n, e := b.reader.Read(p)
	if e == io.EOF {
		b.once.Do(func() { close(b.done) })
	}
	return n, e
}
func (b *memoryReadBarrier) Close() error { return nil }
func TestMemoryHTTPHostCloseCancelsAcceptedStoreWriteBeforeMemoryOwner(t *testing.T) {
	f := newProofHostFixture(t)
	<-f.memory.warmed
	r, e := composeMemoryHTTP(context.Background(), f.store, f.tokens, f.policy, f.memory)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	held, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var releaseOnce sync.Once
	unhold := func() { releaseOnce.Do(func() { close(release) }) }
	defer unhold()
	go func() {
		holderDone <- f.store.WithWrite(context.Background(), func(_ *sql.Tx) error { close(held); <-release; return nil })
	}()
	<-held
	body := &memoryReadBarrier{reader: strings.NewReader(`{"scope":"workspace","kind":"fact","title":"queued","body":"must never commit after helper close","source_kind":"manual"}`), done: make(chan struct{})}
	req := f.request("POST", "/api/v1/workspaces/"+f.workspace+"/memories", "")
	req.Header.Set("Content-Type", "application/json")
	req.Body = body
	requestDone := make(chan struct{})
	go func() { defer close(requestDone); r.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.done:
	case <-time.After(3 * time.Second):
		unhold()
		t.Fatal("accepted write body was not decoded")
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		unhold()
		t.Fatal("Close did not cancel/join accepted work while Store writer held")
	}
	<-requestDone
	unhold()
	if e = <-holderDone; e != nil {
		t.Fatal(e)
	}
	var count int
	if e = f.store.Reader.QueryRow("SELECT count(*) FROM memories WHERE title='queued'").Scan(&count); e != nil || count != 0 {
		t.Fatal("late accepted write committed", count, e)
	}
	if !f.memory.available(f.store) {
		t.Fatal("helper closed shared Memory owner")
	}
}
func TestMemoryHTTPHostResolverCarriesCredentialRootAndMixedStoreRefusal(t *testing.T) {
	f := newProofHostFixture(t)
	actor, e := f.tokens.Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	sid := "managed-context"
	actor.ManagedSessionID = &sid
	resolve := memoryHTTPResolve(f.tokens)
	for _, method := range []string{"GET", "POST"} {
		req := f.request(method, "/api/v1/workspaces/"+f.workspace+"/memories", "")
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, actor))
		a, e := resolve(req)
		if e != nil {
			t.Fatal(e)
		}
		cred := auth.RequestCredentialFrom(req.Context())
		if !cred.Agent || cred.RootWithheld != (method == "POST") || auth.RootAuthority(req.Context(), a.EffectiveUser) != (method == "GET") {
			t.Fatal(method, cred)
		}
	}
	other := newProofHostFixture(t)
	if r, e := composeMemoryHTTP(context.Background(), f.store, other.tokens, f.policy, f.memory); e == nil || r != nil {
		t.Fatal("accepted unrelated credential authority", r, e)
	}
	if r, e := composeMemoryHTTP(context.Background(), f.store, f.tokens, f.policy, other.memory); e == nil || r != nil {
		t.Fatal("accepted unrelated Memory authority", r, e)
	}
}

func TestMemoryHTTPHostSourceScratchGuardRunsAfterAuthBeforeFeature(t *testing.T) {
	f := newProofHostFixture(t)
	r, e := composeMemoryHTTP(context.Background(), f.store, f.tokens, f.policy, f.memory)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	for _, path := range []string{"/api/v1/workspaces/scratch/memories", "/api/v1/workspaces/scr%61tch/memory/search"} {
		method, body := "GET", ""
		if strings.HasSuffix(path, "search") {
			method, body = "POST", `{}`
		}
		if w := call(t, r, method, path, body, "", nil); w.Code != 401 {
			t.Fatal("scratch bypassed authentication", w.Code)
		}
		w := f.call(r, method, path, body)
		if w.Code != 404 || w.Body.Len() != 0 {
			t.Fatal("source scratch guard leaked knowledge/feature error", w.Code, w.Body.String())
		}
		actor, e := f.tokens.Authenticate(context.Background(), f.token)
		if e != nil {
			t.Fatal(e)
		}
		actor.MCPOnly = true
		actor.Scope = &auth.SessionScope{SessionID: "s", OTPPending: true}
		req := f.request(method, path, body)
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, actor))
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 404 || w.Body.Len() != 0 {
			t.Fatal("feature/scoped guard ran before scratch guard", w.Code, w.Body.String())
		}
	}
}
