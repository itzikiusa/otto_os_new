package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/identity"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/swarmrepo"
	"otto/internal/workspaces"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProductSwarmBridgeActualStoredPlanIdempotenceAndDiscoveryReads(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	p := f.options.Product
	if e := bindProductSwarm(p, f.runtime); e != nil {
		t.Fatal(e)
	}
	h := dispatchProduct(http.NotFoundHandler(), p)
	story, e := p.repo.CreateStory(b.ctx, productrepo.NewStory{WorkspaceID: b.session.WorkspaceID, SourceKind: "draft", SourceKey: "STORY", Title: "Actual handoff", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.repo.AddVersion(b.ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "plan", BodyMD: "## Task 1: Actual seed\nVerify source", CreatedBy: b.owner.ID}); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/stories/" + story.ID + "/to-swarm"
	status(t, usageHostRequest(h, "POST", path, "{", ""), 401)
	status(t, usageHostRequest(h, "POST", path, "{", b.token), 400)
	first := usageHostRequest(h, "POST", path, "{}", b.token)
	status(t, first, 200)
	var handoff struct {
		Swarm   swarmrepo.Swarm        `json:"swarm"`
		Project swarmrepo.SwarmProject `json:"project"`
		Tasks   []swarmrepo.SwarmTask  `json:"tasks"`
		Created bool                   `json:"created"`
	}
	if e = json.Unmarshal(first.Body.Bytes(), &handoff); e != nil {
		t.Fatal(e)
	}
	if !handoff.Created || handoff.Project.StoryID == nil || *handoff.Project.StoryID != story.ID || len(handoff.Tasks) != 1 || handoff.Tasks[0].Title != "Actual seed" || handoff.Swarm.Status != "paused" {
		t.Fatal(first.Body.String())
	}
	second := usageHostRequest(h, "POST", path, `{"swarm_id":"does-not-exist","name":"ignored on resend"}`, b.token)
	status(t, second, 200)
	var again struct {
		Created bool                   `json:"created"`
		Project swarmrepo.SwarmProject `json:"project"`
	}
	if e = json.Unmarshal(second.Body.Bytes(), &again); e != nil || again.Created || again.Project.ID != handoff.Project.ID {
		t.Fatal(second.Body.String(), e)
	}
	// Existing project must bypass target-swarm resolution, planner and reseeding.
	rows, e := f.runtime.repo.ListTasks(b.ctx, handoff.Project.ID)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	run, e := p.repo.CreateDiscoveryRun(b.ctx, productrepo.NewDiscoveryRun{StoryID: story.ID, WorkspaceID: story.WorkspaceID, SwarmID: handoff.Swarm.ID, ProjectID: handoff.Project.ID, BriefMD: "source brief", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.runtime.repo.UpdateTask(b.ctx, handoff.Tasks[0].ID, swarmrepo.TaskPatch{Status: func() *string { v := "done"; return &v }()}); e != nil {
		t.Fatal(e)
	}
	list := usageHostRequest(h, "GET", "/api/v1/product/stories/"+story.ID+"/discovery-runs", "", b.token)
	status(t, list, 200)
	if !strings.Contains(list.Body.String(), `"derived_status":"done"`) || !strings.Contains(list.Body.String(), `"task_count":1`) || !strings.Contains(list.Body.String(), `"done_count":1`) {
		t.Fatal(list.Body.String())
	}
	detail := usageHostRequest(h, "GET", "/api/v1/product/discovery-runs/"+run.ID, "", b.token)
	status(t, detail, 200)
	if !strings.Contains(detail.Body.String(), `"task_summaries":[["`+handoff.Tasks[0].ID+`",null]]`) || !strings.Contains(detail.Body.String(), `"messages":[]`) {
		t.Fatal(detail.Body.String())
	}
	if e = bindProductSwarm(p, f.runtime); e == nil {
		t.Fatal("duplicate binding")
	}
	if e = p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	status(t, usageHostRequest(h, "GET", "/api/v1/product/discovery-runs/"+run.ID, "", b.token), 503)
	if e = b.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	if b.manager.LiveCount() != 0 {
		t.Fatal("source private tests started provider")
	}
}

func TestProductSwarmBridgeRepeatableDiscoveryActualActivationAndFailureOrdering(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	p := f.options.Product
	if e := bindProductSwarm(p, f.runtime); e != nil {
		t.Fatal(e)
	}
	h := dispatchProduct(http.NotFoundHandler(), p)
	story, e := p.repo.CreateStory(b.ctx, productrepo.NewStory{WorkspaceID: b.session.WorkspaceID, SourceKind: "draft", SourceKey: "DISC", Title: "Investigate only", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	route := "/api/v1/product/stories/" + story.ID + "/discover"
	var firstProject string
	for n := 1; n <= 2; n++ {
		response := usageHostRequest(h, "POST", route, "", b.token)
		status(t, response, 200)
		var value struct {
			Run     productrepo.DiscoveryRun `json:"run"`
			Swarm   swarmrepo.Swarm          `json:"swarm"`
			Project swarmrepo.SwarmProject   `json:"project"`
			Tasks   []swarmrepo.SwarmTask    `json:"tasks"`
		}
		if e = json.Unmarshal(response.Body.Bytes(), &value); e != nil {
			t.Fatal(e)
		}
		if value.Project.StoryID != nil || value.Run.StoryID != story.ID || value.Run.ProjectID != value.Project.ID || value.Swarm.Status != "active" || len(value.Tasks) != 4 || !strings.Contains(value.Run.BriefMD, "Do NOT write production code") {
			t.Fatal(response.Body.String())
		}
		if n == 1 {
			firstProject = value.Project.ID
		} else if firstProject == value.Project.ID || !strings.HasSuffix(value.Project.Name, "(run 2)") {
			t.Fatal("discovery was not repeatable", response.Body.String())
		}
	}
	if project, e := f.runtime.repo.ProjectForStory(b.ctx, story.ID); e != nil || project != nil {
		t.Fatal("discovery stole implementation linkage", project, e)
	}
	// The real activation path is now closed, without closing the borrowed rows.
	// Source writes project/tasks/run/event BEFORE the activation result is known.
	f.runtime.host.Close()
	response := usageHostRequest(h, "POST", route, `{"name":"Retained after activation failure"}`, b.token)
	status(t, response, 500)
	runs, e := p.repo.ListDiscoveryRunsForStory(b.ctx, story.ID)
	if e != nil || len(runs) != 3 {
		t.Fatal(runs, e)
	}
	var failed *productrepo.DiscoveryRun
	for i := range runs {
		project, e := f.runtime.repo.GetProject(b.ctx, runs[i].ProjectID)
		if e != nil {
			t.Fatal(e)
		}
		if project.Name == "Retained after activation failure" {
			failed = &runs[i]
			if project.StoryID != nil {
				t.Fatal(project)
			}
		}
	}
	if failed == nil {
		t.Fatal("missing retained run")
	}
	tasks, e := f.runtime.repo.ListTasks(b.ctx, failed.ProjectID)
	if e != nil || len(tasks) != 4 {
		t.Fatal(tasks, e)
	}
	section := "discovery"
	events, e := p.repo.ListEvents(b.ctx, story.ID, &section)
	if e != nil || len(events) != 3 {
		t.Fatal(events, e)
	}
	if b.manager.LiveCount() != 0 {
		t.Fatal("closed real planner/no-agents fixture reached provider")
	}
}

func TestProductSwarmBridgeSourceAdmissionRolesBodyAndRichDetail(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	p := f.options.Product
	if e := bindProductSwarm(p, f.runtime); e != nil {
		t.Fatal(e)
	}
	h := dispatchProduct(http.NotFoundHandler(), p)
	story, e := p.repo.CreateStory(b.ctx, productrepo.NewStory{WorkspaceID: b.session.WorkspaceID, SourceKind: "draft", Title: "Role test", CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	team, e := f.runtime.repo.CreateSwarm(b.ctx, swarmrepo.NewSwarm{WorkspaceID: story.WorkspaceID, Name: "Existing paused"})
	if e != nil {
		t.Fatal(e)
	}
	project, e := f.runtime.repo.CreateProject(b.ctx, swarmrepo.NewProject{WorkspaceID: story.WorkspaceID, SwarmID: team.ID, Name: "Discovery data"})
	if e != nil {
		t.Fatal(e)
	}
	run, e := p.repo.CreateDiscoveryRun(b.ctx, productrepo.NewDiscoveryRun{StoryID: story.ID, WorkspaceID: story.WorkspaceID, SwarmID: team.ID, ProjectID: project.ID})
	if e != nil {
		t.Fatal(e)
	}
	task, e := f.runtime.repo.CreateTask(b.ctx, swarmrepo.NewTask{WorkspaceID: story.WorkspaceID, SwarmID: team.ID, ProjectID: project.ID, Title: "Latest summary", Status: "todo", Priority: "medium", DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	for i, summary := range []string{"old", "new"} {
		row, e := f.runtime.repo.CreateRun(b.ctx, swarmrepo.NewRun{WorkspaceID: story.WorkspaceID, SwarmID: team.ID, ProjectID: &project.ID, TaskID: &task.ID, AgentID: "test-agent", Kind: "task", Trigger: "manual"})
		if e != nil {
			t.Fatal(e)
		}
		ptr := &summary
		if _, e = f.runtime.repo.UpdateRun(b.ctx, row.ID, swarmrepo.RunPatch{Summary: &ptr}); e != nil {
			t.Fatal(e)
		}
		stamp := "2026-01-01T00:00:00+00:00"
		if i == 1 {
			stamp = "2026-01-02T00:00:00+00:00"
		}
		if _, e = b.store.Writer.Exec(`UPDATE swarm_runs SET enqueued_at=? WHERE id=?`, stamp, row.ID); e != nil {
			t.Fatal(e)
		}
	}
	for _, kind := range []string{"discovery", "note"} {
		if _, e = f.runtime.repo.CreateMessage(b.ctx, swarmrepo.NewMessage{SwarmID: team.ID, WorkspaceID: story.WorkspaceID, ProjectID: &project.ID, Kind: kind, Body: "actual " + kind, Meta: json.RawMessage(`{}`)}); e != nil {
			t.Fatal(e)
		}
	}
	user, e := identity.New(b.store).Create(b.ctx, "bridge-viewer", "fixture", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(b.store).SetMember(b.ctx, story.WorkspaceID, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	grants := access.NewGrantsRepo(b.store)
	if e = grants.SetGrants(b.ctx, user.ID, []access.Grant{{Feature: access.Product, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	token, e := b.tokens.Issue(b.ctx, user.ID)
	if e != nil {
		t.Fatal(e)
	}
	detail := "/api/v1/product/discovery-runs/" + run.ID
	response := usageHostRequest(h, "GET", detail, "", token)
	status(t, response, 200)
	if !strings.Contains(response.Body.String(), `"task_summaries":[["`+task.ID+`","new"]]`) || !strings.Contains(response.Body.String(), `"body":"actual discovery"`) || strings.Contains(response.Body.String(), `"body":"actual note"`) {
		t.Fatal(response.Body.String())
	}
	response = usageHostRequest(h, "HEAD", detail, "", token)
	status(t, response, 403)
	if response.Body.Len() != 0 {
		t.Fatal("HEAD global rejection body", response.Body.String())
	}
	if e = grants.SetGrants(b.ctx, user.ID, []access.Grant{{Feature: access.Product, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	response = usageHostRequest(h, "HEAD", detail, "", token)
	status(t, response, 200)
	if response.Body.Len() != 0 || response.Header().Get("Content-Length") == "" {
		t.Fatal("HEAD representation", response.Header(), response.Body.String())
	}
	route := "/api/v1/product/stories/" + story.ID + "/to-swarm"
	status(t, usageHostRequest(h, "POST", route, `{"name":1}`, token), 422)
	status(t, usageHostRequest(h, "POST", route, `{"name":"a","name":"b"}`, token), 422)
	status(t, usageHostRequest(h, "POST", route, "{}", token), 403)
	// JSON extraction precedes story lookup, which precedes local role checks.
	status(t, usageHostRequest(h, "POST", "/api/v1/product/stories/missing/to-swarm", `{"name":1}`, token), 422)
	status(t, usageHostRequest(h, "POST", "/api/v1/product/stories/missing/to-swarm", "{}", token), 404)
	if e = workspaces.New(b.store).SetMember(b.ctx, story.WorkspaceID, user.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	other, e := f.runtime.repo.CreateSwarm(b.ctx, swarmrepo.NewSwarm{WorkspaceID: "different-source-workspace", Name: "Wrong scope"})
	if e != nil {
		t.Fatal(e)
	}
	response = usageHostRequest(h, "POST", route, `{"swarm_id":"`+other.ID+`"}`, token)
	status(t, response, 404)
	if !strings.Contains(response.Body.String(), "swarm not found in workspace") {
		t.Fatal(response.Body.String())
	}
	// No route alias or permissive generic method surface.
	status(t, usageHostRequest(h, "DELETE", detail, "", token), 405)
	if b.manager.LiveCount() != 0 {
		t.Fatal("private read fixtures reached provider")
	}
}

func TestProductSwarmBridgeCloseJoinsOriginalBodyAndConstructorBindingFence(t *testing.T) {
	f := newSwarmHostFixture(t)
	p := f.options.Product
	if e := bindProductSwarm(p, f.runtime); e != nil {
		t.Fatal(e)
	}
	body := &productHeldBody{entered: make(chan struct{}), closing: make(chan struct{}), released: make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(body.released) }) }
	defer release()
	defer func() { release(); _ = p.Close(context.Background()) }()
	req := httptest.NewRequest("POST", "/api/v1/product/stories/source-held/discover", nil)
	req.Body = body
	req.Header.Set("Authorization", "Bearer "+f.base.token)
	req.Header.Set("Content-Type", "application/json")
	done := make(chan struct{})
	go func() { defer close(done); p.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("bridge did not enter original body")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e := p.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	select {
	case <-body.closing:
	case <-time.After(time.Second):
		t.Fatal("bridge original Close callback absent")
	}
	select {
	case <-done:
		t.Fatal("released bridge admission before body callback joined")
	default:
	}
	if e := f.base.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	release()
	if e := p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("bridge request did not join")
	}
	if e := bindProductSwarm(p, f.runtime); e == nil {
		t.Fatal("closed owner allowed constructor binding")
	}
}
func TestProductSwarmBridgeRefusesBindingAfterActualHTTPAdmission(t *testing.T) {
	f := newSwarmHostFixture(t)
	p := f.options.Product
	_ = usageHostRequest(p, "GET", "/api/v1/product/stories/never-created", "", f.base.token)
	if e := bindProductSwarm(p, f.runtime); e == nil {
		t.Fatal("late binding after admitted HTTP")
	}
}

func TestProductSwarmBridgeActualHostCopiesCanonicalPlannerPathCapture(t *testing.T) {
	f := newSwarmHostFixture(t)
	b := f.base
	if e := f.runtime.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	captured := product.CapturePlannerPaths(func(key string) (string, bool) {
		switch key {
		case "HOME":
			return "", true
		case "USERPROFILE":
			return "/ignored-profile", true
		}
		return "", false
	}, "/captured/raw/\xff")
	options := f.options
	options.PlannerPaths = &captured
	actual, e := composeSwarm(b.ctx, b.store, b.tokens, b.policy, b.manager, f.providers, b.bus, options)
	if e != nil {
		t.Fatal(e)
	}
	defer actual.Close(context.Background())
	// This mutable input belongs to the caller. The canonical actual Host seeder
	// must already own a copy; no later HOME or temporary-root lookup is allowed.
	*captured.Home = "/mutated-home"
	captured.TempDir = "/mutated-temp"
	p := options.Product
	if e = bindProductSwarm(p, actual); e != nil {
		t.Fatal(e)
	}
	cwd := "~/alias/../repo"
	story, e := p.repo.CreateStory(b.ctx, productrepo.NewStory{WorkspaceID: b.session.WorkspaceID, SourceKind: "draft", Title: "Captured path", CWD: &cwd, CreatedBy: b.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.repo.AddVersion(b.ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "plan", BodyMD: "## Actual saved task\nNo planner executable required", CreatedBy: b.owner.ID}); e != nil {
		t.Fatal(e)
	}
	response := usageHostRequest(dispatchProduct(http.NotFoundHandler(), p), "POST", "/api/v1/product/stories/"+story.ID+"/to-swarm", "{}", b.token)
	status(t, response, 200)
	var value struct {
		Project swarmrepo.SwarmProject `json:"project"`
	}
	if e = json.Unmarshal(response.Body.Bytes(), &value); e != nil {
		t.Fatal(e)
	}
	if value.Project.RepoPath == nil || *value.Project.RepoPath != "/alias/../repo" {
		t.Fatal("actual bridge failed source empty HOME/raw alias capture", response.Body.String())
	}
	if got := actual.host.ProductTaskSeeder().PlannerCWD(swarmrepo.SwarmProject{}); got != "/captured/raw/�" {
		t.Fatal("actual shared canonical planner did not own temp capture", got)
	}
	if b.manager.LiveCount() != 0 {
		t.Fatal("captured-path fixture started provider")
	}
}
