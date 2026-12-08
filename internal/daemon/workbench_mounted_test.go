package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/secrets"
	"otto/internal/workbench"
	"otto/internal/workspaces"
	"testing"
)

func workbenchActualFixture(t *testing.T) (*bootFixture, string, string) {
	t.Helper()
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	o := privateFixtureFacts(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	o.Usage = privateUsageAdapters(o.Home)
	app, e := newApplication(ctx, store, o)
	if e != nil {
		store.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() { app.Close(); store.Close() })
	f := &bootFixture{app, store, o}
	u, token := seedAccount(t, f, "workbench-owner", true)
	ws, e := workspaces.New(store).Create(ctx, "Workbench", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	return f, token, ws.ID
}
func TestIntegratedWorkbenchSourceRoutes(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	base := "/api/v1/workspaces/" + ws + "/workbench"
	status(t, call(t, f.app.handler, "GET", base+"/docs", "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", base+"/docs", "", token, nil), 200)
	resp := call(t, f.app.handler, "POST", base+"/docs", `{"name":"notes","content":"a"}`, token, nil)
	status(t, resp, 201)
	var d workbench.DocFull
	if e := json.Unmarshal(resp.Body.Bytes(), &d); e != nil {
		t.Fatal(e)
	}
	p := base + "/docs/" + d.ID
	status(t, call(t, f.app.handler, "GET", p, "", token, nil), 200)
	status(t, call(t, f.app.handler, "PATCH", p, `{"content":"b","if_hash":"stale"}`, token, nil), 409)
	status(t, call(t, f.app.handler, "PATCH", p, `{"content":"b"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "GET", p+"/revisions", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", p+"/revisions/1", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", p+"/diff?from=1", "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", p+"/revisions/1/restore", "", token, nil), 200)
	status(t, call(t, f.app.handler, "DELETE", p, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", p+"/restore", "", token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", base+"/docs", "", "", nil), 401)
	status(t, call(t, f.app.handler, "PUT", base+"/docs", "", token, nil), 405)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/workbench/docs", "", token, nil), 200)
}
