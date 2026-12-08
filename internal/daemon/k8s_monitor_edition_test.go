package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/k8shttp"
)

func TestIntegratedK8sMonitorEditionPreservesSavedStateAndAdmission(t *testing.T) {
	f := integrated(t, nil)
	ctx := context.Background()
	rootUser, root := seedAccount(t, f, "monitor-edition-root", true)
	member, token := seedAccount(t, f, "monitor-edition-member", false)
	handler := f.app.handler
	base := "/api/v1/k8s/clusters"
	created := call(t, handler, http.MethodPost, base, `{"name":"offline fixture","context_name":"private-context"}`, root, nil)
	status(t, created, http.StatusCreated)
	var cluster k8s.Cluster
	if err := json.Unmarshal(created.Body.Bytes(), &cluster); err != nil || cluster.ID == "" {
		t.Fatal(cluster, err)
	}

	repo := k8s.NewMonitorRepo(f.store)
	config := k8s.DefaultMonitorConfig(cluster.ID)
	config.IntervalSecs = 73
	config.Namespaces = json.RawMessage(`["fixture"]`)
	saved, err := repo.UpsertConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	item := base + "/" + cluster.ID
	path := item + "/monitor"
	status(t, call(t, handler, http.MethodGet, path, "", "", nil), http.StatusUnauthorized)
	status(t, call(t, handler, http.MethodGet, path, "", token, nil), http.StatusForbidden)
	grants := access.NewGrantsRepo(f.store)
	if err = grants.SetGrants(ctx, member.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	mcp, err := auth.New(f.store).IssueMCPToken(ctx, member.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, handler, http.MethodGet, path, "", mcp, nil), http.StatusForbidden)
	status(t, call(t, handler, http.MethodGet, base+"/absent/monitor", "", token, nil), http.StatusNotFound)
	method := call(t, handler, http.MethodDelete, path, "", root, nil)
	status(t, method, http.StatusMethodNotAllowed)
	if got := method.Header().Get("Allow"); got != "GET,HEAD,PUT" {
		t.Fatalf("Allow = %q", got)
	}

	policies := access.NewResourceAccessRepo(f.store)
	policy, err := policies.GetLivePolicy(ctx, access.K8sCluster, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Mode = access.Enforced
	scope := []string{"namespace:fixture"}
	policy.Rules = []access.AccessRule{
		{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: member.ID, Effect: access.Allow, Operations: []string{"discover", "metrics"}, GrantableOperations: []string{}, Children: &scope},
	}
	savedPolicy, err := policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: rootUser.ID})
	if err != nil {
		t.Fatal(err)
	}
	configBody, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, handler, http.MethodPut, path, string(configBody), token, nil), http.StatusForbidden)
	malformedStatus := http.StatusUnprocessableEntity
	if builtinK8sMonitorEditionDisabled {
		malformedStatus = http.StatusForbidden
	}
	malformed := call(t, handler, http.MethodPut, path, `{}`, token, nil)
	status(t, malformed, malformedStatus)
	if !builtinK8sMonitorEditionDisabled && !strings.Contains(malformed.Body.String(), "missing field `enabled`") {
		t.Fatal(malformed.Body.String())
	}
	status(t, call(t, handler, http.MethodGet, path+"/workloads?ns=other", "", token, nil), http.StatusForbidden)
	status(t, call(t, handler, http.MethodGet, path+"/health", "", token, nil), http.StatusForbidden)
	status(t, call(t, handler, http.MethodGet, path+"/workloads?ns=Bad_Name", "", token, nil), http.StatusBadRequest)
	status(t, call(t, handler, http.MethodPost, path+"/run", "", token, nil), http.StatusForbidden)

	result := call(t, handler, http.MethodGet, path, "", root, nil)
	if (f.app.kubernetes.supervisor == nil) != builtinK8sMonitorEditionDisabled {
		t.Fatal("monitor supervisor does not match the built edition")
	}
	if builtinK8sMonitorEditionDisabled {
		status(t, result, http.StatusNotImplemented)
		status(t, call(t, handler, http.MethodGet, path+"/workloads?ns=fixture", "", token, nil), http.StatusNotImplemented)
		if code := jsonBody(t, result)["code"]; code != "feature_disabled" {
			t.Fatal(code)
		}
		methods := 0
		for _, route := range k8shttp.Routes() {
			if !strings.Contains(route.Pattern, "/monitor") {
				continue
			}
			endpoint := strings.ReplaceAll(route.Pattern, "{id}", cluster.ID)
			if strings.HasSuffix(endpoint, "/monitor/series") {
				endpoint += "?metric=fixture_metric"
			}
			for _, method := range route.Methods {
				methods++
				payload := ""
				if method == http.MethodPut {
					payload = `{"enabled":true}`
				}
				out := call(t, handler, method, endpoint, payload, root, nil)
				if out.Code != http.StatusNotImplemented || (method == http.MethodHead && out.Body.Len() != 0) {
					t.Fatalf("%s %s: %d %s", method, endpoint, out.Code, out.Body.String())
				}
			}
		}
		if methods != 27 {
			t.Fatalf("disabled monitoring bindings = %d, want 27", methods)
		}
	} else {
		status(t, result, http.StatusOK)
		if got := jsonBody(t, result)["config"].(map[string]any)["interval_secs"]; got != float64(config.IntervalSecs) {
			t.Fatal(got)
		}
	}
	status(t, call(t, handler, http.MethodGet, item, "", root, nil), http.StatusOK)
	status(t, call(t, handler, http.MethodGet, "/api/v1/k8s/status", "", root, nil), http.StatusOK)
	status(t, call(t, handler, http.MethodGet, path+"/unknown", "", root, nil), http.StatusNotFound)
	if actual, err := repo.GetConfig(ctx, cluster.ID); err != nil || actual == nil || !reflect.DeepEqual(*actual, saved) {
		t.Fatalf("saved config changed, want %+v, got %+v, error %v", saved, actual, err)
	}
	if actual, err := policies.GetLivePolicy(ctx, access.K8sCluster, cluster.ID); err != nil || !reflect.DeepEqual(actual, savedPolicy) {
		t.Fatalf("saved resource policy changed, want %+v, got %+v, error %v", savedPolicy, actual, err)
	}

	if cap, err := grants.CapabilityOf(ctx, member, access.Kubernetes); err != nil || cap != access.View {
		t.Fatal(cap, err)
	}
}
