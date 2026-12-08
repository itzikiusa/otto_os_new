package daemon

import (
	"context"
	"otto/internal/automation"
	"otto/internal/workgraph"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedMissionRunChannelsSourceMounted(t *testing.T) {
	f := integrated(t, nil)
	if err := f.app.startBackground(context.Background()); err != nil {
		t.Fatal(err)
	}
	owner, token := seedAccount(t, f, "mounted-mission-run-channels-owner", true)
	for _, path := range []string{
		"/api/v1/workspaces/scratch/integrations",
		"/api/v1/workspaces/scratch/runs",
		"/api/v1/workspaces/scratch/workgraph/summary",
	} {
		t.Run(path, func(t *testing.T) { status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401) })
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/integrations", "", token, nil), 200)
	if f.app.mission.graph != f.app.transcripts.graph || f.app.mission.mirror != f.app.transcripts.mirror {
		t.Fatal("Mission duplicated graph or mirror")
	}
	ws, err := workspaces.New(f.store).Create(context.Background(), "Actual Mission mount", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	goal, err := automation.NewGoalLoopsRepo(f.store).Create(context.Background(), automation.NewGoalLoop{WorkspaceID: ws.ID, Name: "private mounted source", RepoPath: t.TempDir(), CreatedBy: owner.ID, Definition: automation.GoalLoopDefinition{Title: "private mounted source"}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig()})
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/workgraph"
	status(t, call(t, f.app.handler, "POST", base+"/backfill", "", token, nil), 200)
	item, err := f.app.mission.graph.Repo().FindBySource(context.Background(), ws.ID, workgraph.KindGoalLoop, goal.ID)
	if err != nil || item == nil {
		t.Fatal("actual parent projection missing", item, err)
	}
	status(t, call(t, f.app.handler, "GET", base+"/items/"+item.ID, "", token, nil), 200)
	// Public webhook dispatch must reach its own method guard without Bearer auth.
	status(t, call(t, f.app.handler, "GET", "/api/v1/webhooks/scratch/run", "", "", nil), 405)
}
