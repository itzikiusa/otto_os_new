package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/k8s"
	"strings"
	"testing"
)

func TestReadHTTPSourceNamespaceFallbackAndResourceCacheAdmission(t *testing.T) {
	calls := 0
	f := registry(t, fixtureExecutor(func(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
		calls++
		return k8s.CLIOutput{Status: 1, Stderr: "Forbidden"}, nil
	}))
	w := f.req("POST", "clusters", `{"name":"saved","context_name":"ctx","known_namespaces":["shop","payments"]}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	cache := k8s.NewListCache()
	gateways := k8s.NewListGateways(k8s.ProxyOptions{TempDir: t.TempDir(), Environment: []string{}})
	t.Cleanup(gateways.Close)
	h, e := NewReads(ReadsOptions{RegistryOptions: RegistryOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Store: f.store, Clusters: f.srv}, Lists: cache, Gateways: gateways, Dashboard: &k8s.ReadFlights{}})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	w = f.req("GET", "clusters/"+c.ID+"/namespaces", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"shop"`) || !strings.Contains(w.Body.String(), `"name":"payments"`) || calls != 2 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	if e := f.srv.Repo().SetCapabilities(context.Background(), c.ID, json.RawMessage(`{"metrics_server":false,"argo_rollouts":false,"argocd":false,"checked_at":"2026-01-01T00:00:00Z"}`)); e != nil {
		t.Fatal(e)
	}
	ns := "shop"
	listed := k8s.BuildListed("pods", []k8s.Row{}, false)
	cache.Put(k8s.ListCacheKey(c.ID, "pods", &ns, nil, nil, false), listed)
	r := httptest.NewRequest("GET", "/api/v1/k8s/clusters/"+c.ID+"/resources?kind=pods&ns=shop", nil)
	r.Header.Set("If-None-Match", `W/"`+listed.Version+`"`)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 304 || w.Header().Get("ETag") != `"`+listed.Version+`"` || w.Body.Len() != 0 || calls != 2 {
		t.Fatal(w.Code, w.Body.String(), w.Header(), calls)
	}
	w = f.req("GET", "clusters/"+c.ID+"/resources?kind=pods&ns=shop", "")
	if w.Code != 200 || w.Body.String() != listed.Body || calls != 2 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	// Cache and ETag cannot bypass per-request resource authorization.
	u, e := identity.New(f.store).Create(context.Background(), "cached-denied", "hash", "Denied", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	f.a = auth.Context{RealUser: u, EffectiveUser: u}
	w = f.req("GET", "clusters/"+c.ID+"/resources?kind=pods&ns=shop", "")
	if w.Code != 404 || calls != 2 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	for _, tc := range []struct {
		path string
		code int
		text string
	}{{"resources", 400, "missing field `kind`"}, {"resources?kind=bad", 400, "unknown kind 'bad'"}, {"resources?kind=pods&kind=pods", 400, "duplicate field `kind`"}, {"resource?kind=pods&name=", 404, "Kubernetes cluster"}, {"pods/shop/--bad/containers", 400, "invalid Kubernetes pod name"}, {"pods/shop/name/containers", 403, "pod container access is not granted"}} {
		w = f.req("GET", "clusters/"+c.ID+"/"+tc.path, "")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	f.guardErr = core.Error{Kind: core.Forbidden, Detail: "host deny"}
	w = f.req("HEAD", "clusters/"+c.ID+"/resources?kind=bad", "")
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
