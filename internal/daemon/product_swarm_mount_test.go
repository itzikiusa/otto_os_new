package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/productrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"strings"
	"sync"
	"testing"
	"time"
)

// Only actual application dispatch/admission can satisfy these predicates. The
// shared real runner is closed before requests, never replaced with a callback.
func TestApplicationProductSwarmHandoffMountedWithSourceCapturedPaths(t *testing.T) {
	t.Parallel()
	rawHome := ""
	rawTemp := t.TempDir() + "/alias/.."
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		prior := o.ProviderHost.LookupEnv
		o.ProviderHost.LookupEnv = func(key string) (string, bool) {
			switch key {
			case "HOME":
				return rawHome, true
			case "USERPROFILE":
				return "/ignored-source-fallback", true
			case "TMPDIR":
				return rawTemp, true
			}
			return prior(key)
		}
	})
	f.app.database.orchestrator.Close()
	const missing = "/api/v1/product/stories/private-missing/to-swarm"
	status(t, call(t, f.app.handler, "POST", missing, "{", "", nil), 401)
	if f.app.swarm.host.Bindings().Products != f.app.product.repo || f.app.swarm.host.Bindings().Manager != f.app.sessions || f.app.swarm.host.Bindings().Store != f.store || f.app.swarm.host.Bindings().Events != f.app.eventBus {
		t.Fatal("actual application replaced Product/Swarm authority")
	}
	// Construction owns the source capture, rather than asking this mutable
	// caller again when a route expands the story cwd or starts planning.
	rawHome = "/changed-after-construction"
	rawTemp = "/changed-temp"
	user, token := seedAccount(t, f, "actual-handoff-owner", true)
	root := t.TempDir()
	body, _ := json.Marshal(map[string]string{"name": "Actual Product handoff", "root_path": root})
	response := call(t, f.app.handler, "POST", "/api/v1/workspaces", string(body), token, nil)
	status(t, response, 200)
	workspace := jsonBody(t, response)["id"].(string)
	cwd := "~/source-alias/../repo"
	story, e := productrepo.New(f.store).CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: workspace, SourceKind: "draft", SourceKey: "APP-HANDOFF", Title: "Actual handoff", CWD: &cwd, CreatedBy: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = productrepo.New(f.store).AddVersion(context.Background(), productrepo.NewVersion{StoryID: story.ID, Kind: "plan", BodyMD: "## Task 1: Actual persisted seed\nNo provider required", CreatedBy: user.ID}); e != nil {
		t.Fatal(e)
	}
	route := "/api/v1/product/stories/" + story.ID + "/to-swarm"
	response = call(t, f.app.handler, "POST", route, "{}", token, nil)
	status(t, response, 200)
	var value struct {
		Swarm   swarmrepo.Swarm        `json:"swarm"`
		Project swarmrepo.SwarmProject `json:"project"`
		Tasks   []swarmrepo.SwarmTask  `json:"tasks"`
		Created bool                   `json:"created"`
	}
	if e = json.Unmarshal(response.Body.Bytes(), &value); e != nil {
		t.Fatal(e)
	}
	if !value.Created || value.Project.StoryID == nil || *value.Project.StoryID != story.ID || value.Project.RepoPath == nil || *value.Project.RepoPath != "/source-alias/../repo" || len(value.Tasks) != 1 || value.Tasks[0].Title != "Actual persisted seed" || value.Swarm.Status != "paused" {
		t.Fatal(response.Body.String())
	}
	response = call(t, f.app.handler, "POST", route, `{"swarm_id":"ignored-on-resend"}`, token, nil)
	status(t, response, 200)
	if !strings.Contains(response.Body.String(), `"created":false`) || !strings.Contains(response.Body.String(), value.Project.ID) {
		t.Fatal(response.Body.String())
	}
	persisted, e := swarmrepo.New(f.store).ProjectForStory(context.Background(), story.ID)
	if e != nil || persisted == nil || persisted.ID != value.Project.ID {
		t.Fatal(persisted, e)
	}
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("actual handoff fixture started provider")
	}
}

func TestApplicationProductDiscoveryMountedActualRowsAndBorrowedShutdown(t *testing.T) {
	t.Parallel()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		prior := o.ProviderHost.LookupEnv
		tmp := t.TempDir()
		o.ProviderHost.LookupEnv = func(key string) (string, bool) {
			if key == "TMPDIR" {
				return tmp, true
			}
			return prior(key)
		}
	})
	// Actual shared Orchestrator remains the selected concrete owner, but refuses
	// all child admission. Discovery source fallback must still persist four tasks.
	f.app.database.orchestrator.Close()
	status(t, call(t, f.app.handler, "GET", "/api/v1/product/stories/private-missing/discovery-runs", "", "", nil), 401)
	user, token := seedAccount(t, f, "actual-discovery-owner", true)
	wsBody, _ := json.Marshal(map[string]string{"name": "Actual discovery", "root_path": t.TempDir()})
	response := call(t, f.app.handler, "POST", "/api/v1/workspaces", string(wsBody), token, nil)
	status(t, response, 200)
	workspace := jsonBody(t, response)["id"].(string)
	story, e := productrepo.New(f.store).CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: workspace, SourceKind: "draft", SourceKey: "APP-DISC", Title: "Investigate actual rows", CreatedBy: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	route := "/api/v1/product/stories/" + story.ID + "/discover"
	response = call(t, f.app.handler, "POST", route, "{}", token, nil)
	status(t, response, 200)
	var result struct {
		Run     productrepo.DiscoveryRun `json:"run"`
		Swarm   swarmrepo.Swarm          `json:"swarm"`
		Project swarmrepo.SwarmProject   `json:"project"`
		Tasks   []swarmrepo.SwarmTask    `json:"tasks"`
	}
	if e = json.Unmarshal(response.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	if result.Project.StoryID != nil || result.Run.ProjectID != result.Project.ID || result.Run.StoryID != story.ID || result.Swarm.Status != "active" || len(result.Tasks) != 4 || !strings.Contains(result.Run.BriefMD, "Do NOT write production code") {
		t.Fatal(response.Body.String())
	}
	list := call(t, f.app.handler, "GET", "/api/v1/product/stories/"+story.ID+"/discovery-runs", "", token, nil)
	status(t, list, 200)
	if !strings.Contains(list.Body.String(), `"task_count":4`) || !strings.Contains(list.Body.String(), result.Run.ID) {
		t.Fatal(list.Body.String())
	}
	detail := call(t, f.app.handler, "GET", "/api/v1/product/discovery-runs/"+result.Run.ID, "", token, nil)
	status(t, detail, 200)
	if !strings.Contains(detail.Body.String(), `"messages":[]`) || !strings.Contains(detail.Body.String(), `"task_summaries":[[`) {
		t.Fatal(detail.Body.String())
	}
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("actual closed planner/no-agents fixture started provider")
	}
	// Hold the actual accepted route's original cancellation callback. Borrowed
	// Swarm must stay owned until Product ingress drains, then all teardown joins.
	body := &productHeldBody{entered: make(chan struct{}), closing: make(chan struct{}), released: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(body.released) }) }
	defer release()
	req := httptest.NewRequest("POST", route, nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:32123"
	req.Body = body
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("actual discovery route never read body")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-body.closing:
	case <-time.After(time.Second):
		t.Fatal("original body Close callback not armed")
	}
	select {
	case <-f.app.swarm.httpDone:
		t.Fatal("Swarm ownership released before accepted Product bridge original callback joined")
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case <-closed:
		t.Fatal("actual app Close returned before original callback joined")
	default:
	}
	release()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("actual app Close did not join")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("actual bridge HTTP did not join")
	}
	if e = f.store.Reader.Ping(); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/product/discovery-runs/"+result.Run.ID, "", token, nil), 503)
}
