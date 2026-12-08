package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/workspaces"
	"testing"
)

// Root mounts the concrete helper after its independent review. This test first
// records the real application's missing route, rather than a substituted leaf.
func TestIntegratedDesignHallActualBaseRoutes(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "design-integrated-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private Design", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/design/projects", "", "", nil), 401)
	body, _ := json.Marshal(map[string]string{"workspace_id": ws.ID, "format": "html", "title": "Private design", "content": "<h1>Actual</h1>"})
	r := call(t, f.app.handler, "POST", "/api/v1/design/artifacts", string(body), token, nil)
	status(t, r, 201)
	var v struct {
		Artifact struct {
			ID string `json:"id"`
		} `json:"artifact"`
	}
	if e = json.Unmarshal(r.Body.Bytes(), &v); e != nil || v.Artifact.ID == "" {
		t.Fatal(r.Body.String(), e)
	}
	r = call(t, f.app.handler, "GET", "/api/v1/design/artifacts/"+v.Artifact.ID+"/content", "", token, nil)
	status(t, r, 200)
	if r.Body.String() != "<h1>Actual</h1>" {
		t.Fatal(r.Body.String())
	}
	report := call(t, f.app.handler, "POST", "/api/v1/design/admin/import", `{}`, token, nil)
	status(t, report, 200)
	if !json.Valid(report.Body.Bytes()) {
		t.Fatal("legacy import report is not JSON", report.Body.String())
	}
}
