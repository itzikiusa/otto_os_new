package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/swarmrepo"
	"testing"
)

// Unlike the source no-Swarm-host branch, this application already owns real
// Swarm rows in its selected Store. The mounted handler must receive that repo.
func TestIntegratedProductMountedSwarmReadsActualSelectedStore(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	draft := productMountedDraft(t, f, token, ws)
	ctx := context.Background()
	repo := swarmrepo.New(f.store)
	swarm, err := repo.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: ws, Name: "Mounted private Swarm", Config: json.RawMessage(`{}`), CreatedBy: draft.Story.CreatedBy})
	if err != nil {
		t.Fatal(err)
	}
	project, err := repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: swarm.ID, WorkspaceID: ws, Name: "Mounted linked project", StoryID: &draft.Story.ID, CreatedBy: draft.Story.CreatedBy})
	if err != nil {
		t.Fatal(err)
	}
	task, err := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: project.ID, SwarmID: swarm.ID, WorkspaceID: ws, Title: "Mounted task", Status: "todo", Priority: "high", DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`[]`), CreatedBy: draft.Story.CreatedBy})
	if err != nil {
		t.Fatal(err)
	}
	run, err := repo.CreateRun(ctx, swarmrepo.NewRun{SwarmID: swarm.ID, WorkspaceID: ws, ProjectID: &project.ID, AgentID: "unlaunched-private-agent", Kind: "task", Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	result := json.RawMessage(`{"artifacts":["actual-artifact"]}`)
	resultPointer := &result
	cost := 2.5
	costPointer := &cost
	if _, err = repo.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Result: &resultPointer, CostUSD: &costPointer}); err != nil {
		t.Fatal(err)
	}
	response := call(t, f.app.handler, http.MethodGet, "/api/v1/product/stories/"+draft.Story.ID+"/swarm", "", token, nil)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var got struct {
		Project   *swarmrepo.SwarmProject `json:"project"`
		Tasks     []swarmrepo.SwarmTask   `json:"tasks"`
		Runs      []swarmrepo.SwarmRun    `json:"runs"`
		Artifacts []string                `json:"artifacts"`
		Cost      float64                 `json:"cost_usd"`
	}
	if err = json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Project == nil || got.Project.ID != project.ID || len(got.Tasks) != 1 || got.Tasks[0].ID != task.ID || len(got.Runs) != 1 || got.Runs[0].ID != run.ID || len(got.Artifacts) != 1 || got.Artifacts[0] != "actual-artifact" || got.Cost != 2.5 {
		t.Fatalf("mounted Product masked actual same-store Swarm rows: %s", response.Body.String())
	}
}
