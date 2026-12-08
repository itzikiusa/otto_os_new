package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/k8s"
	"strings"
	"testing"
)

// Only the mounted application handler is exercised here. Root owns mounting;
// this test must not compose a second router to hide a production route404.
func TestIntegratedKubernetesMountedStatusMethodsAndRegistry(t *testing.T) {
	f := integrated(t, nil)
	_, root := seedAccount(t, f, "mounted-k8s-root", true)
	status(t, call(t, f.app.handler, "GET", "/api/v1/k8s/status", "", "", nil), 401)
	out := call(t, f.app.handler, "GET", "/api/v1/k8s/status", "", root, nil)
	status(t, out, 200)
	tools := jsonBody(t, out)
	for _, name := range []string{"kubectl", "k9s"} {
		if tools[name].(map[string]any)["installed"] != false {
			t.Fatal("private fixture discovered installed tool", tools)
		}
	}
	head := call(t, f.app.handler, "HEAD", "/api/v1/k8s/status", "", root, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal(head.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/k8s/status", "", root, nil), 405)
	status(t, call(t, f.app.handler, "GET", "/api/v1/k8s/unknown", "", root, nil), 404)
	out = call(t, f.app.handler, "POST", "/api/v1/k8s/clusters", `{"name":"Mounted saved context","context_name":"fixture-context"}`, root, nil)
	status(t, out, 201)
	var cluster k8s.Cluster
	if e := json.Unmarshal(out.Body.Bytes(), &cluster); e != nil || cluster.ID == "" {
		t.Fatal(cluster, e)
	}
	stored, e := k8s.NewClustersRepo(f.store).Get(context.Background(), cluster.ID)
	if e != nil || stored.ContextName != "fixture-context" {
		t.Fatal(stored, e)
	}
	item := "/api/v1/k8s/clusters/" + cluster.ID
	status(t, call(t, f.app.handler, "PATCH", item, `{"name":"Renamed mounted context"}`, root, nil), 200)
	status(t, call(t, f.app.handler, "GET", item, "", root, nil), 200)
	status(t, call(t, f.app.handler, "DELETE", item, "", root, nil), 204)
	status(t, call(t, f.app.handler, "GET", item, "", root, nil), 404)
}
func TestIntegratedKubernetesMountedActualAuthAndCredentialOrder(t *testing.T) {
	f := integrated(t, nil)
	ctx := context.Background()
	user, token := seedAccount(t, f, "mounted-k8s-member", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/k8s/status", "", token, nil), 403)
	if e := access.NewGrantsRepo(f.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Kubernetes, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/k8s/status", "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/k8s/clusters", "{", token, nil), 403)
	mcp, e := auth.New(f.store).IssueMCPToken(ctx, user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	out := call(t, f.app.handler, "POST", "/api/v1/k8s/clusters", "{", mcp, nil)
	if out.Code != 403 || !strings.Contains(out.Body.String(), "mcp-restricted") {
		t.Fatal(out.Code, out.Body.String())
	}
}
