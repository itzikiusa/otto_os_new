package swarm

import (
	"context"
	"encoding/json"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func TestSourceServiceProvenanceRosterAndVerifierInvalidation(t *testing.T) {
	store, repo, row := presetRepository(t)
	ctx := context.Background()
	controls := control.New()
	home := "/private/home/link/.."
	s, e := NewService(ServiceOptions{Store: store, Repository: repo, Control: controls, Home: &home})
	if e != nil {
		t.Fatal(e)
	}
	agent, e := s.CreateAgent(ctx, row, "u", CreateAgentReq{Name: "dev", Provider: "absent"})
	if e != nil {
		t.Fatal(e)
	}
	project, e := s.CreateProject(ctx, row, "u", CreateProjectReq{Name: "p", RepoPath: ptr("~/repo")})
	if e != nil || project.RepoPath == nil || *project.RepoPath != home+"/repo" {
		t.Fatal(project, e)
	}
	task, e := s.CreateTask(ctx, project, "u", CreateTaskReq{Title: "work", AssigneeAgentID: &agent.ID})
	if e != nil || task.Status != "todo" || task.Priority != "medium" {
		t.Fatal(task, e)
	}
	if _, e = s.CreateTask(ctx, project, "u", CreateTaskReq{Title: "foreign", AssigneeAgentID: ptr("missing")}); e == nil {
		t.Fatal("off-roster agent admitted")
	}
	labels := json.RawMessage(`["source-run:forged"]`)
	if _, e = s.UpdateTask(ctx, task.ID, UpdateTaskReq{Labels: &labels}, "editor"); e == nil {
		t.Fatal("forged runtime provenance")
	}
	labels = json.RawMessage(`["source-run:original",1.0]`)
	if _, e = repo.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Labels: &labels}); e != nil {
		t.Fatal(e)
	}
	same := json.RawMessage(`["source-run:original",1e0]`)
	if _, e = s.UpdateTask(ctx, task.ID, UpdateTaskReq{Labels: &same}, "no-change"); e != nil {
		t.Fatal(e)
	}
	edit, e := repo.PromptEdit(ctx, swarmrepo.PromptTask, task.ID)
	if e != nil || edit != nil {
		t.Fatal("source Value numeric equality changed prompt editor", edit, e)
	}
	turn, ok := controls.AdmitVerification(task.ID, agent.ID, row.ID)
	if !ok {
		t.Fatal("verify")
	}
	defer turn.Close()
	if _, e = s.UpdateTask(ctx, task.ID, UpdateTaskReq{Title: ptr("changed"), Status: ptr("todo")}, "editor"); e != nil {
		t.Fatal(e)
	}
	edit, e = repo.PromptEdit(ctx, swarmrepo.PromptTask, task.ID)
	if e != nil || edit == nil || edit.UserID != "editor" || !turn.Cancel.Cancelled() || !controls.AgentUnderVerification(agent.ID) {
		t.Fatal(edit, e, "verifier branch lock")
	}
	detail, e := s.Detail(ctx, row.ID)
	if e != nil || detail.Counts.Agents != 1 || detail.Counts.Tasks != 1 || detail.Counts.Projects != 1 {
		t.Fatal(detail, e)
	}
	if _, e = s.PostHumanMessage(ctx, row, "u", PostMessageReq{Body: "human"}); e != nil {
		t.Fatal(e)
	}
	board, e := s.ListBoard(ctx, row.ID, nil, nil)
	if e != nil || len(board) != 1 || board[0].AuthorUserID == nil || board[0].AuthorAgentID != nil {
		t.Fatal(board, e)
	}
	if e = s.DeleteTask(ctx, task.ID); e != nil {
		t.Fatal(e)
	}
}
func TestSourceServiceActivationGateAndPromptEditors(t *testing.T) {
	store, repo, row := presetRepository(t)
	ctx := context.Background()
	s, e := NewService(ServiceOptions{Store: store, Repository: repo, Control: control.New()})
	if e != nil {
		t.Fatal(e)
	}
	limit := int64(0)
	if _, e = repo.UpdateSwarm(ctx, row.ID, swarmrepo.SwarmPatch{MaxTotalRuns: ptr(&limit)}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.UpdateSwarm(ctx, row.ID, UpdateSwarmReq{Status: ptr("active")}, "u"); e == nil {
		t.Fatal("spent budget activated")
	}
	raised := int64(1)
	active, e := s.UpdateSwarm(ctx, row.ID, UpdateSwarmReq{Status: ptr("active"), MaxTotalRuns: ptr(&raised), Description: ptr("changed")}, "editor")
	if e != nil || active.RunStartedAt == nil || active.Status != "active" {
		t.Fatal(active, e)
	}
	stamp, e := repo.PromptEdit(ctx, swarmrepo.PromptSwarm, row.ID)
	if e != nil || stamp == nil || stamp.UserID != "editor" {
		t.Fatal(stamp, e)
	}
	if e = repo.PauseSwarmWithReason(ctx, row.ID, " "); e != nil {
		t.Fatal(e)
	}
	if _, e = s.UpdateSwarm(ctx, row.ID, UpdateSwarmReq{Status: ptr("active")}, "u"); e == nil {
		t.Fatal("whitespace pause reason trimmed")
	}
	if _, e = NewService(ServiceOptions{Store: store, Repository: swarmrepo.New(nil), Control: control.New()}); e == nil {
		t.Fatal("foreign Store")
	}
}
