package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/events"
	"otto/internal/expr"
	"otto/internal/issues"
	"otto/internal/orderedjson"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/proof"
	"otto/internal/secrets"
	"strings"
	"sync"
	"testing"
	"time"
)

type workflowPublicationFixture struct {
	s        *Service
	store    *Store
	wf       Workflow
	run      WorkflowRun
	host     *WorkflowProductHost
	account  issues.IssueAccount
	story    productrepo.ProductStory
	mu       sync.Mutex
	requests []map[string]any
	peer     *httptest.Server
	entered  chan struct{}
	release  chan struct{}
}

func workflowActualPublicationFixture(t *testing.T, kind string) *workflowPublicationFixture {
	t.Helper()
	s, store, _, _ := workflowService(t)
	f := &workflowPublicationFixture{s: s, store: store}
	f.peer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		f.mu.Lock()
		f.requests = append(f.requests, map[string]any{"method": r.Method, "path": r.URL.Path, "body": body})
		entered, release := f.entered, f.release
		f.mu.Unlock()
		if entered != nil {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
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
			t.Error("unexpected publication path", r.URL.Path)
		}
	}))
	t.Cleanup(f.peer.Close)
	accounts := issues.NewRepository(store.db)
	credentials := secrets.NewFileStore(t.TempDir())
	if e := credentials.Put("private-publication-token", "owned-token"); e != nil {
		t.Fatal(e)
	}
	repo := productrepo.New(store.db)
	service, e := product.NewService(repo, accounts, credentials)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { service.Close(context.Background()) })
	f.host = &WorkflowProductHost{Service: service, Repository: repo}
	s.o.Product = f.host
	f.account, e = accounts.CreateAccount(context.Background(), issues.NewIssueAccount{UserID: "u", Provider: issues.Jira, Label: "Actual publication account", TokenRef: "private-publication-token", BaseURL: f.peer.URL})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.db.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','u','editor')`); e != nil {
		t.Fatal(e)
	}
	detail, e := service.CreateDraft(context.Background(), "w", "u", strPtr("Reviewed title"))
	if e != nil {
		t.Fatal(e)
	}
	f.story = detail.Story
	if _, e = repo.AddVersion(context.Background(), productrepo.NewVersion{StoryID: f.story.ID, Kind: "draft", Title: "Reviewed title", BodyMD: "Reviewed body\nExact café.  ", CreatedBy: "u"}); e != nil {
		t.Fatal(e)
	}
	params := map[string]any{"story_id": f.story.ID, "kind": kind, "account_id": f.account.ID}
	if kind == "jira" {
		params["project_key"] = "PRJ"
	} else {
		params["space_key"] = "RFC"
		params["parent_id"] = "42"
		params["title"] = "Reviewed RFC"
	}
	f.wf, e = store.Create(context.Background(), "w", "Publication", "", "", Graph{Nodes: []Node{{ID: "preview", Kind: "product_publish", Params: encodeRaw(params)}, {ID: "gate", Kind: "human_approval"}, {ID: "live", Kind: "product_publish", Params: json.RawMessage(`{"dry_run":false}`)}}, Edges: []Edge{{ID: "a", Source: "preview", Target: "gate"}, {ID: "b", Source: "gate", Target: "live"}}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	f.run, e = store.CreateRun(context.Background(), f.wf.ID, "w", nil, strPtr("u"))
	if e != nil {
		t.Fatal(e)
	}
	states := []NodeRunState{}
	for _, node := range f.wf.Graph.Nodes {
		states = append(states, NodeRunState{NodeID: node.ID, Status: NodePending, Logs: []string{}, Sessions: []string{}})
	}
	if _, e = store.UpdateRun(context.Background(), f.run.ID, RunRunning, states, nil, false); e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *workflowPublicationFixture) execute(ctx context.Context, node Node, input json.RawMessage) (json.RawMessage, error) {
	out, _, e := f.s.executePublication(ctx, f.run.ID, node, input)
	return out, e
}
func (f *workflowPublicationFixture) approve(t *testing.T, preview json.RawMessage, accepted bool) json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		out json.RawMessage
		e   error
	}
	done := make(chan result, 1)
	go func() {
		out, _, e := f.s.executeApproval(ctx, f.run.ID, f.wf.Graph.Nodes[1], preview)
		done <- result{out, e}
	}()
	eventually(t, func() bool { r, e := f.store.GetRun(ctx, f.run.ID); return e == nil && r.WaitingApproval })
	waiting, e := f.store.GetRun(ctx, f.run.ID)
	if e != nil {
		t.Fatal(e)
	}
	var gate NodeRunState
	for _, n := range waiting.Nodes {
		if n.NodeID == "gate" {
			gate = n
		}
	}
	if _, ok := bindingFields(gate.Output)["publication_preview"]; !ok {
		t.Fatal("pending actual gate did not expose full preview", gate)
	}
	raw, e := wire(gate)
	if e != nil {
		t.Fatal(e)
	}
	version, e := detailVersion([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	var by *string
	if accepted {
		by = strPtr("u")
	}
	rev, e := f.store.RecordApproval(ctx, f.run.ID, "gate", by, "reviewed", &version)
	if e != nil {
		t.Fatal(e)
	}
	_, _ = f.s.o.Events.Publish(events.WorkflowRunUpdated{WorkspaceID: "w", RunID: f.run.ID, Status: "running", NodeID: strPtr("gate"), Rev: rev})
	resultOut := <-done
	if !accepted {
		if resultOut.e == nil {
			t.Fatal("rejected actual gate returned success")
		}
		return nil
	}
	if resultOut.e != nil {
		t.Fatal(resultOut.e)
	}
	row, e := f.store.GetRun(ctx, f.run.ID)
	if e != nil {
		t.Fatal(e)
	}
	for i := range row.Nodes {
		if row.Nodes[i].NodeID == "gate" {
			row.Nodes[i].Status = NodeSuccess
			row.Nodes[i].Output = resultOut.out
		}
	}
	if _, e = f.store.UpdateRunProgress(ctx, row.ID, row.Nodes); e != nil {
		t.Fatal(e)
	}
	return resultOut.out
}
func TestWorkflowPublicationActualDryRunAndApprovedJiraRFCWire(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"jira", "rfc"} {
		t.Run(kind, func(t *testing.T) {
			f := workflowActualPublicationFixture(t, kind)
			preview, e := f.execute(context.Background(), f.wf.Graph.Nodes[0], nil)
			if e != nil {
				t.Fatal(e)
			}
			parsed, e := ParseWorkflowPublicationPreview(bindingFields(preview)["publication_preview"])
			if e != nil || parsed.BodyMD != "Reviewed body\nExact café.  " || string(bindingFields(parsed.Request)["reviewed_content"]) == "null" {
				t.Fatal(parsed, e)
			}
			if parsed.AccountURL != f.peer.URL || parsed.AccountLabel != f.account.Label || publicationString(bindingFields(parsed.Request), "account_id", "") != f.account.ID {
				t.Fatal("dry preview lost destination identity", parsed)
			}
			if kind == "jira" && publicationString(bindingFields(parsed.Request), "project_key", "") != "PRJ" {
				t.Fatal("dry preview lost Jira project", parsed)
			}
			if publicationString(bindingFields(bindingFields(parsed.Request)["reviewed_content"]), "body_sha256", "") != proof.ContentSHA256(parsed.BodyMD) {
				t.Fatal("preview lost reviewed content identity", parsed)
			}
			f.mu.Lock()
			before := len(f.requests)
			f.mu.Unlock()
			if before != 0 {
				t.Fatal("dry run performed a remote action")
			}
			approved := f.approve(t, preview, true)
			if !valueJSONEqual(bindingFields(approved)["publication_preview"], bindingFields(preview)["publication_preview"]) {
				t.Fatal("gate changed frozen preview")
			}
			out, e := f.execute(context.Background(), f.wf.Graph.Nodes[2], approved)
			if e != nil || string(bindingFields(out)["dry_run"]) != "false" {
				t.Fatal(string(out), e)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			publications := 0
			properties := map[string]bool{}
			for _, req := range f.requests {
				if req["method"] != "POST" {
					t.Fatal(req)
				}
				path := req["path"]
				body := req["body"].(map[string]any)
				switch path {
				case "/rest/api/3/issue":
					publications++
					fields := body["fields"].(map[string]any)
					if kind != "jira" || fields["project"].(map[string]any)["key"] != "PRJ" || fields["summary"] != "Reviewed title" {
						t.Fatal(req)
					}
				case "/wiki/rest/api/content":
					publications++
					if kind != "rfc" || body["space"].(map[string]any)["key"] != "RFC" || body["title"] != "Reviewed RFC" || body["ancestors"].([]any)[0].(map[string]any)["id"] != "42" {
						t.Fatal(req)
					}
				case "/wiki/rest/api/content/101/property":
					if kind != "rfc" || body["value"] != "full-width" || len(body) != 2 {
						t.Fatal(req)
					}
					properties[fmt.Sprint(body["key"])] = true
				default:
					t.Fatal(req)
				}
			}
			if publications != 1 {
				t.Fatal(f.requests)
			}
			if kind == "rfc" && len(f.requests) != 3 {
				t.Fatal("expected one create and exactly two property writes", f.requests)
			}
			if kind == "rfc" && (len(properties) != 2 || !properties["content-appearance-draft"] || !properties["content-appearance-published"]) {
				t.Fatal(properties)
			}
			if kind == "jira" && len(properties) != 0 {
				t.Fatal(properties)
			}
		})
	}
}
func TestWorkflowPublicationActualForgedMissingAndDeniedNeverPublish(t *testing.T) {
	t.Parallel()
	f := workflowActualPublicationFixture(t, "jira")
	preview, e := f.execute(context.Background(), f.wf.Graph.Nodes[0], nil)
	if e != nil {
		t.Fatal(e)
	}
	value := objectValue(preview)
	value.Set("approved", true)
	value.Set("approved_by", "u")
	for _, input := range []json.RawMessage{encodeRaw(value), json.RawMessage(`null`)} {
		if _, e = f.execute(context.Background(), f.wf.Graph.Nodes[2], input); e == nil {
			t.Fatal("forged approval published")
		}
	}
	f.approve(t, preview, false)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 0 {
		t.Fatal(f.requests)
	}
}
func TestWorkflowPublicationActualChangedConfigurationAndBodyRequireReview(t *testing.T) {
	t.Parallel()
	f := workflowActualPublicationFixture(t, "jira")
	preview, e := f.execute(context.Background(), f.wf.Graph.Nodes[0], nil)
	if e != nil {
		t.Fatal(e)
	}
	approved := f.approve(t, preview, true)
	for _, override := range []struct{ key, value string }{{"story_id", "different-story"}, {"kind", "rfc"}, {"project_key", "OTHER"}} {
		key := override.key
		node := f.wf.Graph.Nodes[2]
		p := objectValue(node.Params)
		p.Set(key, override.value)
		node.Params = encodeRaw(p)
		if _, e = f.execute(context.Background(), node, approved); e == nil || !strings.Contains(e.Error(), "differs from the approved preview") {
			t.Fatal(key, e)
		}
	}
	forged := objectValue(approved)
	snapshot := objectValue(bindingFields(approved)["publication_preview"])
	request := objectValue(bindingFields(bindingFields(approved)["publication_preview"])["request"])
	request.Set("project_key", "OTHER")
	snapshot.Set("request", request)
	forged.Set("publication_preview", snapshot)
	if _, e = f.execute(context.Background(), f.wf.Graph.Nodes[2], encodeRaw(forged)); e == nil {
		t.Fatal("changed frozen request published")
	}
	if _, e = f.host.Repository.AddVersion(context.Background(), productrepo.NewVersion{StoryID: f.story.ID, Kind: "draft", Title: "Changed", BodyMD: "Changed body", CreatedBy: "u"}); e != nil {
		t.Fatal(e)
	}
	if _, e = f.execute(context.Background(), f.wf.Graph.Nodes[2], approved); e == nil {
		t.Fatal("stale content published")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 0 {
		t.Fatal(f.requests)
	}
}

func valueJSONEqual(a, b json.RawMessage) bool {
	x, e := orderedjson.Decode(a)
	if e != nil {
		return false
	}
	y, e := orderedjson.Decode(b)
	return e == nil && expr.ValueEqual(x, y)
}

func TestWorkflowPublicationActualDriverRequiresPersistedHumanDecision(t *testing.T) {
	t.Parallel()
	f := workflowActualPublicationFixture(t, "jira")
	ctx := context.Background()
	run, e := f.s.Start(ctx, StartRequest{WorkflowID: f.wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	waiting := awaitApproval(t, f.store, run.ID)
	var gate NodeRunState
	for _, node := range waiting.Nodes {
		if node.NodeID == "gate" {
			gate = node
		}
	}
	if gate.Status != NodeRunning || bindingFields(gate.Output)["publication_preview"] == nil {
		t.Fatal("actual driver did not expose current preview", waiting)
	}
	f.mu.Lock()
	count := len(f.requests)
	f.mu.Unlock()
	if count != 0 {
		t.Fatal("published before actual approval")
	}
	raw, e := wire(gate)
	if e != nil {
		t.Fatal(e)
	}
	version, e := detailVersion([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	rev, e := f.store.RecordApproval(ctx, run.ID, "gate", strPtr("u"), "reviewed", &version)
	if e != nil {
		t.Fatal(e)
	}
	f.s.emit(WorkflowRun{ID: run.ID, WorkspaceID: "w", Status: RunRunning, Rev: rev}, &NodeRunState{NodeID: "gate"})
	got := awaitWorkflow(t, f.store, run.ID)
	awaitOwnedExit(t, f.s, run.ID)
	if got.Status != RunSuccess || len(got.Nodes) != 3 || string(bindingFields(got.Nodes[2].Output)["dry_run"]) != "false" {
		t.Fatal(got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 1 {
		t.Fatal(f.requests)
	}
}
func TestWorkflowPublicationCancelAndCloseJoinAcceptedCommit(t *testing.T) {
	t.Parallel()
	f := workflowActualPublicationFixture(t, "jira")
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	f.mu.Lock()
	f.entered = entered
	f.release = release
	f.mu.Unlock()
	ctx := context.Background()
	run, e := f.s.Start(ctx, StartRequest{WorkflowID: f.wf.ID, WorkspaceID: "w", CreatedBy: strPtr("u"), Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	waiting := awaitApproval(t, f.store, run.ID)
	var gate NodeRunState
	for _, node := range waiting.Nodes {
		if node.NodeID == "gate" {
			gate = node
		}
	}
	raw, e := wire(gate)
	if e != nil {
		t.Fatal(e)
	}
	version, e := detailVersion([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	rev, e := f.store.RecordApproval(ctx, run.ID, "gate", strPtr("u"), "reviewed", &version)
	if e != nil {
		t.Fatal(e)
	}
	f.s.emit(WorkflowRun{ID: run.ID, WorkspaceID: "w", Status: RunRunning, Rev: rev}, &NodeRunState{NodeID: "gate"})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual publication never reached private peer")
	}
	if _, e = f.s.Cancel(ctx, run.ID); e != nil {
		t.Fatal(e)
	}
	closed := make(chan struct{})
	go func() { f.s.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Workflow.Close returned before accepted publication committed")
	case <-time.After(20 * time.Millisecond):
	}
	unblock()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Workflow.Close failed to join completed publication")
	}
	story, e := f.host.Repository.GetStory(ctx, f.story.ID)
	if e != nil || story.SourceKind != "jira" {
		t.Fatal("accepted publication was not durably recorded", story, e)
	}
	row, e := f.store.GetRun(ctx, run.ID)
	if e != nil || row.Status != RunCanceled {
		t.Fatal("publication commit overwrote run cancellation", row, e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 1 {
		t.Fatal(f.requests)
	}
}
