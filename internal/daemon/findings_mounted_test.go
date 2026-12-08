package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/findingsrepo"
	"testing"
)

func TestIntegratedFindingManualSourceRoutes(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	for _, q := range []string{`INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('finding-repo','` + ws + `','private','/private','now')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('finding-review','finding-repo',0,'now')`} {
		if _, e := f.store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	r := findingsrepo.New(f.store)
	v, _, e := r.Upsert(ctx, findingsrepo.NewFinding{ReviewID: "finding-review", WorkspaceID: ws, RepoID: "finding-repo", Title: "unsafe query", Body: "body", Severity: "high", Fingerprint: "private", RunID: "run", Reviewer: "review"})
	if e != nil {
		t.Fatal(e)
	}
	p := "/api/v1/findings/" + v.ID
	status(t, call(t, f.app.handler, "GET", p, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", p, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", p+"/jira", `{"project_key":"PROJ"}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", p+"/waive", `{}`, token, nil), 200)
	status(t, call(t, f.app.handler, "POST", p+"/require-approval", ``, token, nil), 200)
	status(t, call(t, f.app.handler, "POST", p+"/approve", `{}`, token, nil), 422)
	status(t, call(t, f.app.handler, "POST", p+"/repo-rule", `{}`, token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", p, ``, token, nil), 405)
	resp := call(t, f.app.handler, "GET", p, "", token, nil)
	var detail struct {
		Events []any `json:"events"`
	}
	if e = json.Unmarshal(resp.Body.Bytes(), &detail); e != nil || len(detail.Events) != 3 {
		t.Fatal(resp.Body.String(), e)
	}
}
