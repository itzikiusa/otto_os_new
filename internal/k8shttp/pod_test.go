package k8shttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/k8s"
	"strings"
	"testing"
)

func podFixture(t *testing.T) (*registryFixture, k8s.Cluster) {
	t.Helper()
	f := registry(t, fixtureExecutor(func(context.Context, k8s.Invocation) (k8s.CLIOutput, error) {
		t.Fatal("saved action/confirmation must not invoke CLI")
		return k8s.CLIOutput{}, nil
	}))
	w := f.req("POST", "clusters", `{"name":"prod","context_name":"ctx","environment":"prod"}`)
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var c k8s.Cluster
	_ = json.Unmarshal(w.Body.Bytes(), &c)
	p := k8s.NewPodHTTP(k8s.ProxyOptions{TempDir: t.TempDir(), Environment: []string{}})
	t.Cleanup(p.Close)
	h, e := NewPodActions(PodActionsOptions{ActionsOptions: ActionsOptions{RegistryOptions: RegistryOptions{Options: Options{Resolve: func(*http.Request) (auth.Context, error) { return f.a, nil }, Policy: NewPolicy(f.store, func(*http.Request, auth.Context, string) error { return f.guardErr })}, Store: f.store, Clusters: f.srv}, Lists: k8s.NewListCache()}, PodHTTP: p})
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	return f, c
}
func TestPodHTTPProdConfirmationAuditAndNoSecretLeak(t *testing.T) {
	f, c := podFixture(t)
	w := f.req("POST", "clusters/"+c.ID+"/pod-http", `{"namespace":"shop","pod":"web","port":8080,"method":"POST","path":"/reload","headers":{"Authorization":"never-log-me","X-Trace":"trace"},"body":"payload"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"code":"confirm_required"`) || !strings.Contains(w.Body.String(), `set confirm_name to \"web\"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	var detail string
	if e := f.store.Reader.QueryRow(`SELECT detail FROM audit_log WHERE action='k8s.pod_http'`).Scan(&detail); e != nil || strings.Contains(detail, "never-log-me") || strings.Contains(detail, "payload") || !strings.Contains(detail, `"body_sha256"`) || !strings.Contains(detail, "confirm_required") {
		t.Fatal(detail, e)
	}
	for _, tc := range []struct {
		body   string
		status int
		text   string
	}{{`{}`, 422, "missing field `namespace`"}, {`{"namespace":"","pod":"p","port":8080,"method":"GET","path":"/"}`, 400, "namespace is required"}, {`{"namespace":"shop","pod":"p","port":8080,"method":"GET","path":"/","headers":{"X-Test":null}}`, 422, "expected a string"}, {`{"namespace":"shop","pod":"p","port":8080,"method":"GET","path":"/","timeout_ms":-1}`, 422, "expected u64"}} {
		w = f.req("POST", "clusters/missing/pod-http", tc.body)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.text) {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
}
func TestSavedPodActionsCRUDSourceValidationAndAudits(t *testing.T) {
	f, c := podFixture(t)
	base := "clusters/" + c.ID + "/pod-actions"
	w := f.req("PUT", base, `{"namespace":" shop ","workload_kind":"deployment","workload":"web","name":" Reload ","method":"post","port":8080,"path":"/reload/{{key}}","headers":{"X-Trace":"trace"},"body_template":""}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var a k8s.PodAction
	if e := json.Unmarshal(w.Body.Bytes(), &a); e != nil || a.BodyTemplate != nil || a.Namespace != "shop" || a.WorkloadKind != "deployments" || a.Name != "Reload" {
		t.Fatal(a, e)
	}
	w = f.req("GET", base+"?namespace=shop&workload_kind=deploy&workload=web", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), a.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("HEAD", base+"?namespace=shop", "")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("PUT", base, `{"namespace":"shop","workload_kind":"deployments","workload":"web","name":"Bad","method":"POST","port":8080,"path":"/","headers":{"Authorization":"secret"}}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "saved actions cannot store credential headers") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("DELETE", base+"/"+a.ID, "")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.req("DELETE", base+"/"+a.ID, "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int
	if e := f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action IN('k8s.pod_action.save','k8s.pod_action.delete')`).Scan(&count); e != nil || count != 2 {
		t.Fatal(count, e)
	}
}
