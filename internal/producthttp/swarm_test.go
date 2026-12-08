package producthttp

import (
	"context"
	"encoding/json"
	"otto/internal/swarmrepo"
	"testing"
)

func TestSourceProductSwarmOptionalHostAndActualLinkedRepository(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	path := "/api/v1/product/stories/ours/swarm"
	w := f.req(t, "alice", "GET", path)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	empty := `{"project":null,"tasks":[],"runs":[],"artifacts":[],"prs":[],"reviews":[],"cost_usd":0.0}`
	if w.Body.String() != empty {
		t.Fatal(w.Body.String())
	}
	options := f.h.o
	repo := swarmrepo.New(f.store)
	options.Swarm = repo
	h, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	f.h = h
	if w = f.req(t, "alice", "GET", path); w.Code != 200 || w.Body.String() != empty {
		t.Fatal(w.Code, w.Body.String())
	}
	ctx := context.Background()
	s, e := repo.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: "ws", Name: "Actual", Config: json.RawMessage(`{}`), CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	sid := "ours"
	p, e := repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: s.ID, WorkspaceID: "ws", Name: "Linked", StoryID: &sid, CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	task, e := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: p.ID, SwarmID: s.ID, WorkspaceID: "ws", Title: "Real task", Status: "todo", Priority: "high", DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`), CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	run, e := repo.CreateRun(ctx, swarmrepo.NewRun{SwarmID: s.ID, WorkspaceID: "ws", ProjectID: &p.ID, AgentID: "source-agent", Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	raw := json.RawMessage(`{"artifacts":["one",7,"one"],"prs":["pr"],"reviews":[null,"review"]}`)
	rp := &raw
	cost := 1.25
	cp := &cost
	if _, e = repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Result: &rp, CostUSD: &cp}); e != nil {
		t.Fatal(e)
	}
	w = f.req(t, "alice", "GET", path)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got struct {
		Project                 *swarmrepo.SwarmProject
		Tasks                   []swarmrepo.SwarmTask
		Runs                    []swarmrepo.SwarmRun
		Artifacts, PRs, Reviews []string
		CostUSD                 float64 `json:"cost_usd"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got.Project == nil || got.Project.ID != p.ID || len(got.Tasks) != 1 || got.Tasks[0].ID != task.ID || len(got.Runs) != 1 || got.Runs[0].ID != run.ID || got.CostUSD != 1.25 {
		t.Fatal(got)
	}
	if len(got.Artifacts) != 2 || got.Artifacts[0] != "one" || got.Artifacts[1] != "one" || len(got.PRs) != 1 || got.PRs[0] != "pr" || len(got.Reviews) != 1 || got.Reviews[0] != "review" {
		t.Fatal(got)
	}
	if _, e = f.store.Writer.Exec(`UPDATE swarm_tasks SET created_at='invalid-source-time' WHERE id=?`, task.ID); e != nil {
		t.Fatal(e)
	}
	w = f.req(t, "alice", "GET", path)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil || len(got.Tasks) != 0 || len(got.Runs) != 1 {
		t.Fatal(got, e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE swarm_runs SET enqueued_at='invalid-source-time' WHERE id=?`, run.ID); e != nil {
		t.Fatal(e)
	}
	w = f.req(t, "alice", "GET", path)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil || len(got.Runs) != 0 || got.CostUSD != 0 {
		t.Fatal(got, e)
	}
	if w = f.req(t, "bob", "GET", path); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = f.req(t, "alice", "HEAD", path); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
}
