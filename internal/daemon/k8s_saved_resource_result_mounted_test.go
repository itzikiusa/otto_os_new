package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/k8s"
	"otto/internal/secrets"
)

type savedResourceResultExecutor struct{ calls atomic.Int32 }

func (f *savedResourceResultExecutor) Execute(_ context.Context, inv k8s.Invocation) (k8s.CLIOutput, error) {
	f.calls.Add(1)
	if inv.Program != "kubectl" || len(inv.Env) != 0 || len(inv.Stdin) != 0 {
		return k8s.CLIOutput{}, fmt.Errorf("unexpected fixture invocation")
	}
	switch {
	case slices.Equal(inv.Args, []string{"config", "view", "--minify", "--flatten", "--raw", "-o", "json", "--context", "alpha"}):
		return k8s.CLIOutput{Stdout: `{"users":[]}`}, nil
	case slices.Equal(inv.Args, []string{"--context", "alpha", "--request-timeout", k8s.RequestTimeout, "get", "pods", "-o", "json", "-n", "fixture-ns"}):
		return k8s.CLIOutput{Stdout: `{"apiVersion":"v1","kind":"PodList","items":[{"apiVersion":"v1","kind":"Pod","metadata":{"name":"alpha-only","namespace":"fixture-ns","uid":"alpha-uid","resourceVersion":"1"},"spec":{"containers":[{"name":"app","image":"fixture.invalid/app"}]},"status":{"phase":"Running"}}]}`}, nil
	default:
		return k8s.CLIOutput{}, fmt.Errorf("unexpected fixture argv: %q", inv.Args)
	}
}

func TestIntegratedKubernetesSavedResourceResultAdmission(t *testing.T) {
	ctx := context.Background()
	executor := &savedResourceResultExecutor{}
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	options := privateFixtureBootOptions(t)
	options.Secrets = secrets.NewFileStore(t.TempDir())
	options.Kubernetes.Executor = executor
	options.apiOrigin = "http://127.0.0.1:1" // Origin for mounted recorders only.
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app: app, store: store, options: options}
	// Use the ordinary list fallback with the in-process executor. The closed
	// gateway cannot start a proxy, and the saved row has no kubeconfig file.
	f.app.kubernetes.gateways.Close()
	owner, ownerToken := seedAccount(t, f, "saved-resource-owner", true)
	viewer, viewerToken := seedAccount(t, f, "saved-resource-viewer", false)
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	handler := f.app.handler
	const clusters = "/api/v1/k8s/clusters"
	created := call(t, handler, http.MethodPost, clusters, `{"name":"Alpha fixture","context_name":"alpha","default_namespace":"fixture-ns"}`, ownerToken, nil)
	status(t, created, http.StatusCreated)
	var cluster k8s.Cluster
	if err := json.Unmarshal(created.Body.Bytes(), &cluster); err != nil || cluster.ID == "" || cluster.ContextName != "alpha" || cluster.KubeconfigPath != nil {
		t.Fatalf("unexpected saved cluster: %+v, %v", cluster, err)
	}
	if err := k8s.NewClustersRepo(f.store).SetCapabilities(ctx, cluster.ID, json.RawMessage(`{"metrics_server":false,"argo_rollouts":false,"argocd":false,"checked_at":"2026-01-01T00:00:00Z"}`)); err != nil {
		t.Fatal(err)
	}
	policies := access.NewResourceAccessRepo(f.store)
	policy, err := policies.GetLivePolicy(ctx, access.K8sCluster, cluster.ID)
	if err != nil {
		t.Fatal(err)
	}
	allowedScope := []string{"namespace:fixture-ns"}
	policy.Mode = access.Enforced
	policy.Rules = append(policy.Rules,
		access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"discover"}},
		access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID, Effect: access.Allow, Operations: []string{"workloads_view"}, Children: &allowedScope},
	)
	policy, err = policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}

	path := clusters + "/" + cluster.ID + "/resources?kind=pods&ns="
	assertDenied := func(ns string, conditional func(*http.Request), calls int32) {
		t.Helper()
		denied := call(t, handler, http.MethodGet, path+ns, "", viewerToken, conditional)
		status(t, denied, http.StatusForbidden)
		if jsonBody(t, denied)["code"] != "forbidden" || denied.Header().Get("ETag") != "" || strings.Contains(denied.Body.String(), "alpha-only") || executor.calls.Load() != calls {
			t.Fatalf("denied read exposed a result or dispatched: %s, calls=%d", denied.Body.String(), executor.calls.Load())
		}
	}
	assertDenied("other-fixture", nil, 0)

	allowed := call(t, handler, http.MethodGet, path+"fixture-ns", "", viewerToken, nil)
	status(t, allowed, http.StatusOK)
	var result struct {
		Kind    string    `json:"kind"`
		Version string    `json:"version"`
		Items   []k8s.Row `json:"items"`
	}
	if err := json.Unmarshal(allowed.Body.Bytes(), &result); err != nil || result.Kind != "pods" || len(result.Items) != 1 ||
		result.Items[0].Name != "alpha-only" || result.Items[0].Namespace != "fixture-ns" || result.Items[0].Status != "Running" || executor.calls.Load() != 2 {
		t.Fatalf("unexpected authorized result: %s, calls=%d, err=%v", allowed.Body.String(), executor.calls.Load(), err)
	}
	etag := allowed.Header().Get("ETag")
	if result.Version == "" || etag != `"`+result.Version+`"` {
		t.Fatalf("missing or invalid list validator: %q", etag)
	}
	conditional := func(req *http.Request) { req.Header.Set("If-None-Match", etag) }
	unchanged := call(t, handler, http.MethodGet, path+"fixture-ns", "", viewerToken, conditional)
	status(t, unchanged, http.StatusNotModified)
	if unchanged.Body.Len() != 0 || executor.calls.Load() != 2 {
		t.Fatal("the cached read dispatched or sent a body")
	}

	policy.Rules = append(policy.Rules, access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: viewer.ID,
		Effect: access.Deny, Operations: []string{"workloads_view"}, Children: &allowedScope})
	if _, err := policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: owner.ID}); err != nil {
		t.Fatal(err)
	}
	assertDenied("fixture-ns", conditional, 2)
}
