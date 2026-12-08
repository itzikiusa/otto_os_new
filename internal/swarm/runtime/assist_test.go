package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

func TestAssistWorkspaceAndGoalGatesPrecedeAnyRealAgentWork(t *testing.T) {
	h, o, req := channelHost(t)
	ctx := context.Background()
	p, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: req.SwarmID, WorkspaceID: req.Workspace.ID, Name: "no goal", CreatedBy: req.User.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.Plan(ctx, req.User, req.Workspace.ID, p.ID); e == nil || e.Error() != "invalid: project has no goal to plan" {
		t.Fatal(e)
	}
	if _, e = h.Plan(ctx, req.User, "another-workspace", p.ID); e == nil || !strings.Contains(e.Error(), "not found: project ") {
		t.Fatal(e)
	}
	if _, e = h.Recruit(ctx, req.User, "another-workspace", swarm.RecruitReq{SwarmID: &req.SwarmID, Role: "Engineer"}); e == nil || !strings.Contains(e.Error(), "not found: swarm ") {
		t.Fatal(e)
	}
	if _, e = h.Recruit(ctx, req.User, req.Workspace.ID, swarm.RecruitReq{Role: "Engineer"}); e == nil {
		t.Fatal("closed real runner fabricated a recruit")
	}
	rows, e := o.Repository.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &req.SwarmID})
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestPlannerWritesActualTasksAndPreservesSourceZipDependencyOrder(t *testing.T) {
	h, o, req := channelHost(t)
	ctx := context.Background()
	p, e := o.Repository.CreateProject(ctx, swarmrepo.NewProject{SwarmID: req.SwarmID, WorkspaceID: req.Workspace.ID, Name: "plan", CreatedBy: req.User.ID})
	if e != nil {
		t.Fatal(e)
	}
	agents, e := o.Repository.ListAgents(ctx, req.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	raw := swarm.ExtractPlan(`{"tasks":[{"title":" ","depends_on_titles":["First"]},{"title":"First","description":"do it","assignee_title":"absent role"},{"title":"Second","depends_on_titles":["First"]}]}`)
	rows, e := h.persistPlannerTasks(ctx, p, agents, req.User.ID, raw)
	if e != nil || len(rows) != 2 || rows[0].Title != "First" || rows[1].Title != "Second" || rows[0].OrderIdx != 1 || rows[0].AssigneeAgentID == nil || *rows[0].AssigneeAgentID != req.AgentID {
		t.Fatal(rows, e)
	}
	// Source zips original inputs with successful rows; do not silently repair
	// skipped-input alignment in the port. It assigns the first input's dep here.
	var dependencies []string
	if e = json.Unmarshal(rows[0].DependsOn, &dependencies); e != nil || len(dependencies) != 1 || dependencies[0] != rows[0].ID {
		t.Fatal(rows[0], e)
	}
	if string(rows[1].DependsOn) != "[]" {
		t.Fatal("source zip behavior changed", rows[1])
	}
}
func TestRecruitDefinitionUsesFullKnownLibraryAndAvailableProvider(t *testing.T) {
	value := swarm.RecruitedAgent{Skills: []swarm.RecruitedSkill{{Name: "known"}, {Name: "hallucinated"}}, SuggestedProvider: "missing"}
	normalizeRecruit(&value, []string{"known"}, []string{"codex", "claude"}, "claude")
	if len(value.Skills) != 1 || value.Skills[0].Name != "known" || value.SuggestedProvider != "claude" {
		t.Fatal(value)
	}
	value.SuggestedProvider = "missing"
	normalizeRecruit(&value, nil, []string{"codex"}, "claude")
	if value.SuggestedProvider != "codex" {
		t.Fatal(value)
	}
	value.SuggestedProvider = "missing"
	normalizeRecruit(&value, nil, nil, "codex")
	if value.SuggestedProvider != "claude" {
		t.Fatal(value)
	}
}
