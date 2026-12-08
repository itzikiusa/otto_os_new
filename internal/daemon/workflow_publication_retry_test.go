//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/issues"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"reflect"
	"sync"
	"testing"
)

// Exact source workflow_product_publish_tests.rs438–539 through the real mounted
// application. Only private SQLite/profile and real loopback publication peers;
// registered directory authority avoids spawning Git or any provider CLI.
func TestIntegratedWorkflowPublicationHTTPRejectsStaleSameRunGateAfterRetry(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"jira", "rfc"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f, token, ws := productMountedFixture(t)
			ctx := context.Background()
			draft := productMountedDraft(t, f, token, ws)
			status(t, call(t, f.app.handler, "PATCH", "/api/v1/product/stories/"+draft.Story.ID+"/draft", `{"title":"Reviewed title","body_md":"Reviewed P1 body"}`, token, nil), 200)
			workspace, e := workspaces.New(f.store).Get(ctx, ws)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = gitservice.NewStore(f.store).CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: ws, Name: "private registered", Path: workspace.RootPath}); e != nil {
				t.Fatal(e)
			}
			var mu sync.Mutex
			requests := []map[string]any{}
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
					t.Error(e)
				}
				mu.Lock()
				requests = append(requests, map[string]any{"method": r.Method, "path": r.URL.Path, "body": body})
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(201)
				switch r.URL.Path {
				case "/rest/api/3/issue":
					io.WriteString(w, `{"id":"101","key":"PRJ-1"}`)
				case "/wiki/rest/api/content":
					io.WriteString(w, `{"id":"101","title":"Reviewed RFC","_links":{"webui":"/spaces/RFC/pages/101"}}`)
				case "/wiki/rest/api/content/101/property":
					io.WriteString(w, `{}`)
				default:
					t.Error("unexpected outbound path", r.Method, r.URL.Path)
				}
			}))
			defer peer.Close()
			account, e := issues.NewRepository(f.store).CreateAccount(ctx, issues.NewIssueAccount{UserID: draft.Story.CreatedBy, Provider: issues.Jira, Label: "Private retry account", Email: "private@example.invalid", TokenRef: "workflow-publication-retry-private", BaseURL: peer.URL})
			if e != nil {
				t.Fatal(e)
			}
			if e = f.options.Secrets.Put(account.TokenRef, "synthetic-private-token"); e != nil {
				t.Fatal(e)
			}
			params := map[string]any{"story_id": draft.Story.ID, "kind": kind, "account_id": account.ID}
			if kind == "jira" {
				params["project_key"] = "PRJ"
			} else {
				params["space_key"] = "RFC"
				params["parent_id"] = "42"
				params["title"] = "Reviewed RFC"
			}
			graph := map[string]any{"nodes": []any{map[string]any{"id": "preview", "kind": "product_publish", "params": params}, map[string]any{"id": "gate", "kind": "human_approval"}, map[string]any{"id": "live", "kind": "product_publish", "params": map[string]any{"dry_run": false}}}, "edges": []any{map[string]any{"id": "a", "source": "preview", "target": "gate"}, map[string]any{"id": "b", "source": "gate", "target": "live"}}}
			raw, e := json.Marshal(map[string]any{"name": "Actual mounted publication retry", "graph": graph})
			if e != nil {
				t.Fatal(e)
			}
			wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/workflows", string(raw), token, nil))
			run := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{}`, token, nil))
			base := "/api/v1/workflow-runs/" + run.ID
			waiting := mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.WaitingApproval })
			if len(waiting.Nodes) != 3 || len(waiting.Nodes[1].Output) == 0 {
				t.Fatal("actual pending gate failed to expose preview", waiting)
			}
			p1 := mountedWorkflowDecode[map[string]any](t, call(t, f.app.handler, "GET", base+"/nodes/gate", "", token, nil))
			first, ok := p1["detail_version"].(string)
			if !ok || first == "" {
				t.Fatal(p1)
			}
			decision := func(approved bool, version *string, credential string) int {
				body := map[string]any{"node_id": "gate", "approved": approved}
				if version != nil {
					body["expected_detail_version"] = *version
				}
				b, _ := json.Marshal(body)
				return call(t, f.app.handler, "POST", base+"/approve", string(b), credential, nil).Code
			}
			// Original S3-01 guard is exercised against this real publication gate too.
			child, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, CreatedBy: draft.Story.CreatedBy, Kind: sessionmodel.Agent, Provider: "claude", CWD: workspace.RootPath, Meta: json.RawMessage(`{}`)})
			if e != nil {
				t.Fatal(e)
			}
			managed, _, e := auth.New(f.store).IssueSessionAPIToken(ctx, draft.Story.CreatedBy, child.ID)
			if e != nil {
				t.Fatal(e)
			}
			if got := decision(true, &first, managed); got != 403 {
				t.Fatal("managed token passed publication gate", got)
			}
			still, e := workflows.NewStore(f.store).GetRun(ctx, run.ID)
			if e != nil || !still.WaitingApproval {
				t.Fatal(still, e)
			}
			if got := decision(false, &first, token); got != 200 {
				t.Fatal("initial rejection", got)
			}
			mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunError })
			status(t, call(t, f.app.handler, "PATCH", "/api/v1/product/stories/"+draft.Story.ID+"/draft", `{"title":"Reviewed P2 title","body_md":"Reviewed P2 body"}`, token, nil), 200)
			status(t, call(t, f.app.handler, "POST", base+"/retry-node", `{"node_id":"preview","include_downstream":true}`, token, nil), 200)
			mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.WaitingApproval })
			p2 := mountedWorkflowDecode[map[string]any](t, call(t, f.app.handler, "GET", base+"/nodes/gate", "", token, nil))
			second, ok := p2["detail_version"].(string)
			if !ok || second == "" || first == second {
				t.Fatal("P2 must differ from P1", first, p2)
			}
			if got := decision(true, &first, token); got != 409 {
				t.Fatal("P1 approved P2 in same run/gate", got)
			}
			still, e = workflows.NewStore(f.store).GetRun(ctx, run.ID)
			if e != nil || !still.WaitingApproval {
				t.Fatal(still, e)
			}
			mu.Lock()
			before := len(requests)
			mu.Unlock()
			if before != 0 {
				t.Fatal("stale approval performed outbound publication")
			}
			if got := decision(true, nil, token); got != 409 {
				t.Fatal("missing review version approved preview", got)
			}
			if got := decision(true, &second, token); got != 200 {
				t.Fatal("current human approval rejected", got)
			}
			mountedWorkflowWait(t, f, run.ID, func(r workflows.WorkflowRun) bool { return r.Status == workflows.RunSuccess })
			mu.Lock()
			defer mu.Unlock()
			createPath := "/rest/api/3/issue"
			if kind == "rfc" {
				createPath = "/wiki/rest/api/content"
			}
			creates := 0
			properties := map[string]int{}
			for _, r := range requests {
				if r["method"] != "POST" {
					t.Fatal(r)
				}
				payload := r["body"].(map[string]any)
				if r["path"] == createPath {
					creates++
					if kind == "jira" {
						fields := payload["fields"].(map[string]any)
						encoded, _ := json.Marshal(issues.TextToADF("Reviewed P2 body"))
						var adf any
						json.Unmarshal(encoded, &adf)
						if fields["summary"] != "Reviewed P2 title" || fields["project"].(map[string]any)["key"] != "PRJ" || !reflect.DeepEqual(fields["description"], adf) {
							t.Fatal(payload)
						}
					} else {
						storage, e := issues.MarkdownToStorage("Reviewed P2 body")
						if e != nil {
							t.Fatal(e)
						}
						if payload["title"] != "Reviewed RFC" || payload["space"].(map[string]any)["key"] != "RFC" || payload["body"].(map[string]any)["storage"].(map[string]any)["value"] != storage {
							t.Fatal(payload)
						}
					}
				} else {
					if kind != "rfc" || r["path"] != "/wiki/rest/api/content/101/property" || len(payload) != 2 || payload["value"] != "full-width" {
						t.Fatal(r)
					}
					key, ok := payload["key"].(string)
					if !ok {
						t.Fatal(r)
					}
					properties[key]++
				}
			}
			if creates != 1 {
				t.Fatal(requests)
			}
			if kind == "rfc" && (len(requests) != 3 || properties["content-appearance-draft"] != 1 || properties["content-appearance-published"] != 1) {
				t.Fatal(requests)
			}
			if kind == "jira" && len(requests) != 1 {
				t.Fatal(requests)
			}
		})
	}
}
