package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/modelcatalog"
	"path/filepath"
	"testing"
	"time"
)

func TestModelCatalogHostViewerPolicyAndLateMarker(t *testing.T) {
	f := newUsageHostFixture(t)
	calls := 0
	r, e := composeModelCatalog(f.ctx, f.store, f.tokens, f.policy, modelcatalog.Options{FetchText: func(context.Context, string) (string, error) { calls++; return "", nil }, Probe: func(context.Context) ([]modelcatalog.Pair, error) { calls++; return nil, nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	u, token := seedAccount(t, &bootFixture{store: f.store}, "private-model-viewer", false)
	if e = f.policy.grants.SetGrants(f.ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"GET", "HEAD"} {
		req := httptest.NewRequest(method, "/api/v1/providers/models", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	body := newUsageStalledBody()
	defer body.Close()
	req := usageBodyRequest(body, token)
	req.URL.Path = "/api/v1/providers/models/refresh"
	req.Method = "POST"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 403 || calls != 0 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	usageBodyUntouched(t, body)
	dir, e := ownedStateDirectory(f.ctx, f.store)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = r.Start(f.ctx); e == nil {
		t.Fatal("refresher activated validation-only snapshot marked after composition")
	}
}
func TestModelCatalogHostCloseJoinsAcceptedBodyAndPreservesStore(t *testing.T) {
	f := newUsageHostFixture(t)
	r, e := composeModelCatalog(f.ctx, f.store, f.tokens, f.policy, modelcatalog.Options{FetchText: func(context.Context, string) (string, error) { return "", nil }, Probe: func(context.Context) ([]modelcatalog.Pair, error) { return nil, nil }})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	body := newUsageStalledBody()
	defer body.Close()
	req := usageBodyRequest(body, f.token)
	req.URL.Path = "/api/v1/providers/models/refresh"
	req.Method = "POST"
	done := make(chan struct{})
	go func() { r.ServeHTTP(httptest.NewRecorder(), req); close(done) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("accepted JSON body not read")
	}
	closed := make(chan struct{})
	go func() { r.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close failed to interrupt/join accepted body")
	}
	select {
	case <-done:
	default:
		t.Fatal("Close returned before request joined")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	after := newUsageStalledBody()
	defer after.Close()
	req = usageBodyRequest(after, f.token)
	req.URL.Path = "/api/v1/providers/models/refresh"
	req.Method = "POST"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	usageBodyUntouched(t, after)
}
