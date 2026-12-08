package brokershttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/brokers"
	"otto/internal/brokersrepo"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type fixture struct {
	h         *Handler
	svc       *brokers.Service
	store     *state.Store
	user      identity.User
	token     string
	workspace string
}

func setup(t *testing.T, root bool) *fixture {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "fixture.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	user, e := identity.New(store).Create(ctx, "fixture", "unused", "Fixture", root)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(store).Create(ctx, "Fixture", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	svc, e := brokers.NewService(brokersrepo.NewClusters(store), secrets.NewFileStore(t.TempDir()), brokers.ServiceOptions{Ops: brokersrepo.NewOps(store), Audit: brokersrepo.NewAudit(store)})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(svc.Close)
	repo := auth.New(store)
	token, _, e := repo.IssueAPIToken(ctx, user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	h, e := New(Options{Service: svc, Store: store, Roles: access.NewRoleChecker(store), Resolve: func(r *http.Request) (auth.Context, error) {
		return repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	return &fixture{h, svc, store, user, token, ws.ID}
}
func (f *fixture) cluster(t *testing.T, extra string, workspace *string) string {
	t.Helper()
	var req brokers.UpsertClusterReq
	if e := req.UnmarshalJSON([]byte(`{"name":"c","bootstrap_servers":"127.0.0.1:1"` + extra + `}`)); e != nil {
		t.Fatal(e)
	}
	c, e := f.svc.CreateCluster(context.Background(), workspace, f.user.ID, req)
	if e != nil {
		t.Fatal(e)
	}
	return c.ID
}
func (f *fixture) call(method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.token)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func replayBody(confirm bool) string {
	if confirm {
		return `{"source_topic":"a","target_topic":"b","selector":{"type":"latest","count":0},"confirm":true}`
	}
	return `{"source_topic":"a","target_topic":"b","selector":{"type":"latest","count":0}}`
}
func TestSourceLagAlertsListIs200WhenWiredLikeDaemon(t *testing.T) {
	f := setup(t, true)
	id := f.cluster(t, "", nil)
	w := f.call("GET", "/brokers/clusters/"+id+"/lag-alerts", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceGuardedClustersRefuseEveryMutationWithoutConfirm(t *testing.T) {
	for _, tc := range []struct{ extra, why string }{{`,"environment":"prod"`, "production"}, {`,"read_only":true`, "read-only"}} {
		t.Run(tc.why, func(t *testing.T) {
			f := setup(t, true)
			id := f.cluster(t, tc.extra, nil)
			p := "/brokers/clusters/" + id
			for _, r := range []struct{ method, path, body string }{{"POST", p + "/topics", `{"name":"t"}`}, {"DELETE", p + "/topics/t", ""}, {"PUT", p + "/topics/t/configs", `{"configs":[]}`}, {"POST", p + "/topics/t/produce", `{"value":"v"}`}, {"POST", p + "/groups/g/reset", `{"mode":"earliest"}`}, {"POST", p + "/replay", replayBody(false)}} {
				w := f.call(r.method, r.path, r.body)
				if w.Code != 403 || !strings.Contains(w.Body.String(), tc.why) {
					t.Fatal(r.method, r.path, w.Code, w.Body.String())
				}
			}
			if w := f.call("POST", p+"/replay", replayBody(true)); w.Code != 400 {
				t.Fatal(w.Code, w.Body.String())
			}
		})
	}
}
func TestSourceDevAndGuardedDryRunPassGuard(t *testing.T) {
	f := setup(t, true)
	dev := f.cluster(t, `,"environment":"dev"`, nil)
	prod := f.cluster(t, `,"environment":"prod"`, nil)
	if w := f.call("POST", "/brokers/clusters/"+dev+"/replay", replayBody(false)); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := httptest.NewRequest("POST", "/api/v1/brokers/clusters/"+prod+"/groups/g/reset?dry_run=true", strings.NewReader(`{"mode":"earliest"}`)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code == 403 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceGlobalClusterMutationsNeedDatabaseEditGrant(t *testing.T) {
	f := setup(t, false)
	id := f.cluster(t, "", nil)
	g := access.NewGrantsRepo(f.store)
	if e := g.SetGrants(context.Background(), f.user.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	w := f.call("DELETE", "/brokers/clusters/"+id, "")
	if w.Code != 403 || !strings.Contains(w.Body.String(), "Database") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := g.SetGrants(context.Background(), f.user.ID, []access.Grant{{Feature: access.Database, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w = f.call("DELETE", "/brokers/clusters/"+id, "")
	if w.Code == 403 || w.Code < 200 || w.Code >= 300 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestAlertDeleteCannotUseEditableURLClusterToDeleteOtherCluster(t *testing.T) {
	f := setup(t, false)
	other, e := identity.New(f.store).Create(context.Background(), "other", "unused", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.store).Create(context.Background(), "Other", t.TempDir(), other.ID)
	if e != nil {
		t.Fatal(e)
	}
	a := f.cluster(t, "", &f.workspace)
	b := f.cluster(t, "", &ws.ID)
	alert, e := f.svc.CreateLagAlert(context.Background(), b, brokers.NewLagAlertReq{Topic: "t", GroupName: "g", Threshold: 10})
	if e != nil {
		t.Fatal(e)
	}
	w := f.call("DELETE", "/brokers/clusters/"+a+"/lag-alerts/"+alert.ID, "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	remain, e := brokersrepo.NewOps(f.store).ListAlerts(context.Background(), b)
	if e != nil || len(remain) != 1 || remain[0].ID != alert.ID {
		t.Fatal(remain, e)
	}
	w = f.call("DELETE", "/brokers/clusters/"+b+"/lag-alerts/"+alert.ID, "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	own, e := f.svc.CreateLagAlert(context.Background(), a, brokers.NewLagAlertReq{Topic: "t", GroupName: "g", Threshold: 10})
	if e != nil {
		t.Fatal(e)
	}
	w = f.call("DELETE", "/brokers/clusters/"+a+"/lag-alerts/"+own.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestHTTPBoundaryRoutingTypedBodyAndGlobalCreation(t *testing.T) {
	f := setup(t, true)
	id := f.cluster(t, "", nil)
	p := "/brokers/clusters/" + id
	w := f.call("HEAD", p, "")
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "0" {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	w = f.call("GET", p+"/topics/stats", "")
	if w.Code != 405 || !strings.Contains(w.Header().Get("Allow"), "POST") {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	w = f.call("PATCH", p, `{"name":"one","name":"two","bootstrap_servers":"x"}`)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "duplicate field") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", "/workspaces/"+f.workspace+"/brokers/clusters", `{"name":"global","bootstrap_servers":"x","unknown":"\ud800"}`)
	var c brokers.BrokerCluster
	if e := json.Unmarshal(w.Body.Bytes(), &c); w.Code != 201 || e != nil || c.WorkspaceID != nil {
		t.Fatal(w.Code, w.Body.String(), e)
	}
	w = f.call("DELETE", p+"/topics/t?confirm=TRUE", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Failed to deserialize query string") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("GET", p+"/topics/%FF", "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid UTF-8") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestEverySourceRouteUsesMatchedHostGuardBeforeServiceAndCannotBypassConstructor(t *testing.T) {
	f := setup(t, true)
	if _, e := New(Options{Service: f.svc, Store: f.store, Roles: access.NewRoleChecker(f.store), Resolve: f.h.o.Resolve}); e == nil {
		t.Fatal("missing host policy accepted")
	}
	routes := []struct{ method, path string }{
		{"GET", "/workspaces/w/brokers/clusters"}, {"POST", "/workspaces/w/brokers/clusters"},
		{"GET", "/brokers/clusters/c"}, {"PATCH", "/brokers/clusters/c"}, {"DELETE", "/brokers/clusters/c"},
		{"POST", "/brokers/clusters/c/test"}, {"GET", "/brokers/clusters/c/overview"}, {"GET", "/brokers/clusters/c/metrics"},
		{"GET", "/brokers/clusters/c/topics"}, {"POST", "/brokers/clusters/c/topics"}, {"GET", "/brokers/clusters/c/topics/t"}, {"DELETE", "/brokers/clusters/c/topics/t"},
		{"GET", "/brokers/clusters/c/topics/t/stats"}, {"POST", "/brokers/clusters/c/topics/stats"}, {"GET", "/brokers/clusters/c/topics/t/configs"}, {"PUT", "/brokers/clusters/c/topics/t/configs"},
		{"POST", "/brokers/clusters/c/topics/t/consume"}, {"POST", "/brokers/clusters/c/topics/t/produce"}, {"GET", "/brokers/clusters/c/groups"}, {"GET", "/brokers/clusters/c/groups/g"}, {"POST", "/brokers/clusters/c/groups/g/reset"},
		{"POST", "/brokers/clusters/c/replay"}, {"GET", "/brokers/clusters/c/schema-registry/subjects"}, {"GET", "/brokers/clusters/c/schema-registry/subjects/s/versions"}, {"GET", "/brokers/clusters/c/schema-registry/subjects/s/versions/v"}, {"POST", "/brokers/clusters/c/schema-registry/subjects/s/compatibility"},
		{"GET", "/brokers/clusters/c/lag-alerts"}, {"POST", "/brokers/clusters/c/lag-alerts"}, {"DELETE", "/brokers/clusters/c/lag-alerts/a"},
	}
	called := 0
	pattern := ""
	f.h.o.Guard = func(_ *http.Request, _ auth.Context, p string) error {
		called++
		pattern = p
		return forbidden("owned-host-denial")
	}
	for _, rt := range routes {
		r := httptest.NewRequest(rt.method, "/api/v1"+rt.path, nil)
		r.Header.Set("Authorization", "Bearer "+f.token)
		if !f.h.Handles(r) {
			t.Fatal("missing source route", rt)
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "owned-host-denial") || !strings.HasPrefix(pattern, "/api/v1/") {
			t.Fatal(rt, w.Code, w.Body.String(), pattern)
		}
	}
	if called != 29 {
		t.Fatal("host policy missed a source route", called)
	}
	w := f.call("GET", "/brokers/clusters/c/unknown", "")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "/api/v1/brokers/clusters/c", nil)
	w = httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != 401 || called != 29 {
		t.Fatal("unauthenticated request reached host handler", w.Code, called)
	}
}
func TestWorkspaceRoleAndBatchBodyGuardsPrecedeAnyBrokerCall(t *testing.T) {
	f := setup(t, false)
	id := f.cluster(t, "", &f.workspace)
	if e := workspaces.New(f.store).SetMember(context.Background(), f.workspace, f.user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	w := f.call("PATCH", "/brokers/clusters/"+id, `{"name":"updated","bootstrap_servers":"x"}`)
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	names := make([]string, 501)
	raw, _ := json.Marshal(map[string]any{"names": names})
	w = f.call("POST", "/brokers/clusters/"+id+"/topics/stats", string(raw))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "at most 500") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.call("POST", "/brokers/clusters/"+id+"/topics/t/consume", `{"limit":null}`)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestConfigurationAuditKeepsSourceValueInsertionOrder(t *testing.T) {
	f := setup(t, true)
	id := f.cluster(t, "", nil)
	f.svc.AuditWrite(context.Background(), id, f.user.ID, "alter_configs", configurationAudit("<topic>", 2))
	var raw string
	if e := f.store.Reader.QueryRowContext(context.Background(), "SELECT detail FROM broker_write_audit WHERE cluster_id=? AND operation='alter_configs'", id).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	if raw != `{"topic":"<topic>","count":2}` {
		t.Fatal("source json! insertion order changed", raw)
	}
}
