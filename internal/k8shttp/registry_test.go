package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/k8s"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type registryFixture struct {
	store    *state.Store
	h        http.Handler
	a        auth.Context
	srv      *k8s.ClusterService
	guardErr error
}

type fixtureExecutor func(context.Context, k8s.Invocation) (k8s.CLIOutput, error)

func (f fixtureExecutor) Execute(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
	return f(ctx, i)
}
func registry(t *testing.T, executors ...k8s.Executor) *registryFixture {
	t.Helper()
	ctx := context.Background()
	s := policyStore(t)
	u, e := identity.New(s).Create(ctx, "http-root", "hash", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	home := t.TempDir()
	empty := ""
	var executor k8s.Executor
	if len(executors) > 0 {
		executor = executors[0]
	}
	srv, e := k8s.NewClusterService(k8s.ClusterServiceOptions{Store: s, Executor: executor, Secrets: secrets.NewFileStore(t.TempDir()), Events: bus, DataDir: t.TempDir(), Home: &home, LookupEnv: func(string) (string, bool) { return "", false }, Locator: k8s.ToolLocator{Path: &empty, Home: &home, SystemBins: []string{}}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { srv.Close(); bus.Close() })
	f := &registryFixture{store: s, a: auth.Context{RealUser: u, EffectiveUser: u}, srv: srv}
	f.h, e = NewRegistry(RegistryOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(s, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Store: s, Clusters: srv})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *registryFixture) req(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1/k8s/"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestRegistryHTTPCRUDAndExactBodyExtraction(t *testing.T) {
	f := registry(t)
	for _, tc := range []struct {
		body string
		code int
		text string
	}{{`{}`, 422, "missing field `name`"}, {`{"name":"x","context_name":null}`, 422, "expected a string"}, {`{"name":"x","name":"y","context_name":"ctx"}`, 422, "duplicate field `name`"}, {`{"name":"x","context_name":"ctx","known_namespaces":[null]}`, 422, "expected a string"}, {`{"name":"x","context_name":"ctx","unused":"\ud800"}`, 201, ""}} {
		w := f.req("POST", "clusters", tc.body)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	w := f.req("POST", "clusters", `{"name":"second","context_name":"ctx","known_namespaces":["Shop","shop","PAYMENTS"]}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	if strings.Join(c.KnownNamespaces, ",") != "payments,shop" {
		t.Fatal(c)
	}
	for _, method := range []string{"GET", "HEAD"} {
		w = f.req(method, "clusters/"+c.ID, "")
		if w.Code != 200 || method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w = f.req("PATCH", "clusters/"+c.ID, `{"name":" renamed ","default_namespace":""}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"renamed"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("GET", "clusters", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var list []k8s.Cluster
	if e := json.Unmarshal(w.Body.Bytes(), &list); e != nil || len(list) != 2 {
		t.Fatal(list, e)
	}
	w = f.req("DELETE", "clusters/"+c.ID, "")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("GET", "clusters/"+c.ID, "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		method, path string
		code         int
	}{{"GET", "clusters/import", 405}, {"POST", "clusters/x", 405}, {"GET", "clusters/", 404}, {"GET", "status/x", 404}, {"GET", "clusters/x/capabilities?refresh=yes", 400}, {"HEAD", "clusters/x/capabilities?refresh=yes", 400}} {
		w = f.req(tc.method, tc.path, "")
		if w.Code != tc.code || tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	// Human credential-class refusal happens before the malformed JSON extractor.
	sid := "managed"
	f.a.ManagedSessionID = &sid
	w = f.req("PATCH", "clusters/x", `{`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "person signed in") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestRegistryHTTPRedactsConfigurationButPreservesKnownNamespaceHints(t *testing.T) {
	f := registry(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "private.yaml")
	if e := os.WriteFile(path, []byte("apiVersion: v1\nkind: Config\n"), 0600); e != nil {
		t.Fatal(e)
	}
	body, _ := json.Marshal(map[string]any{"name": "visible", "context_name": "secret-ctx", "kubeconfig_path": path, "default_namespace": "shop", "known_namespaces": []string{"shop"}})
	w := f.req("POST", "clusters", string(body))
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil {
		t.Fatal(e)
	}
	u, e := identity.New(f.store).Create(ctx, "read-only", "hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(ctx, access.K8sCluster, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	p.Mode = access.Enforced
	p.Rules = []access.AccessRule{{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover"}}}
	if _, e = repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: f.a.EffectiveUser.ID}); e != nil {
		t.Fatal(e)
	}
	f.a = auth.Context{RealUser: u, EffectiveUser: u}
	for _, path := range []string{"clusters", "clusters/" + c.ID} {
		w = f.req("GET", path, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "secret-ctx") || strings.Contains(w.Body.String(), path) || strings.Contains(w.Body.String(), `"default_namespace"`) || !strings.Contains(w.Body.String(), `"context_name":""`) || !strings.Contains(w.Body.String(), `"created_by":null`) || !strings.Contains(w.Body.String(), `"known_namespaces":["shop"]`) {
			t.Fatal(w.Body.String())
		}
	}
	// Enforced View admits the route before JSON; malformed payload wins over
	// the handler's configure denial. Well-formed payload reaches real ACL.
	w = f.req("PATCH", "clusters/"+c.ID, `{`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Failed to parse") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("PATCH", "clusters/"+c.ID, `{"name":"denied"}`)
	if w.Code != 403 || !strings.Contains(w.Body.String(), "configure") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestRegistryImportIgnoresUnknownFieldsAndUsesActualService(t *testing.T) {
	calls := 0
	f := registry(t, fixtureExecutor(func(ctx context.Context, i k8s.Invocation) (k8s.CLIOutput, error) {
		calls++
		if !strings.Contains(strings.Join(i.Args, " "), "config view -o json") {
			t.Fatal(i)
		}
		return k8s.CLIOutput{Stdout: `{"contexts":[{"name":"ctx","context":{"cluster":"c","namespace":"shop"}}],"clusters":[{"name":"c","cluster":{"server":"https://synthetic.invalid"}}]}`}, nil
	}))
	w := f.req("POST", "clusters/import", `{"name":"imported","kubeconfig_yaml":"apiVersion: v1\nkind: Config\n","known_namespaces":[null],"source":23,"kubeconfig_path":23}`)
	if w.Code != 201 || calls != 1 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	var c k8s.Cluster
	if e := json.Unmarshal(w.Body.Bytes(), &c); e != nil || c.Source != k8s.Imported {
		t.Fatal(c, e)
	}
	w = f.req("DELETE", "clusters/"+c.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestClusterCreateUsesSourceStructSequenceFieldOrder(t *testing.T) {
	f := registry(t)
	w := f.req("POST", "clusters", `["sequence",null,null,"ctx",null,null,null,null]`)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"context_name":"ctx"`) {
		t.Fatal(w.Code, w.Body.String())
	}
}
