package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/swarmrepo"
	"testing"
	"time"
)

func verifyingFixture(t *testing.T) (*Host, swarmrepo.SwarmTask, string) {
	t.Helper()
	ops, _ := concreteVerifyOps(t)
	return ops.host, ops.task, ops.dev.ID
}
func waitVerificationClosed(t *testing.T, h *Host, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for h.options.Control.IsVerifying(id) {
		if time.Now().After(deadline) {
			t.Fatal("owned controller did not drain")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestActualVerificationControllerBranchlessCompletesAndRecoveryFindsNoAssignee(t *testing.T) {
	h, task, dev := verifyingFixture(t)
	ctx := context.Background()
	if !h.StartVerification(task, dev) {
		t.Fatal("initial controller admission failed")
	}
	waitVerificationClosed(t, h, task.ID)
	row, e := h.options.Repository.GetTask(ctx, task.ID)
	if e != nil || row.Status != "done" {
		t.Fatal(row, e)
	}
	if _, e = h.options.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("verifying"), AssigneeAgentID: nullablePointer[string](nil)}); e != nil {
		t.Fatal(e)
	}
	h.RecoverVerifications(ctx, task.SwarmID)
	row, e = h.options.Repository.GetTask(ctx, task.ID)
	if e != nil || row.Status != "blocked" {
		t.Fatal("stranded task with no assignee retained", row, e)
	}
}
func TestActualVerificationControllerFailedProvenanceReadHoldsInsteadOfCompletes(t *testing.T) {
	h, task, dev := verifyingFixture(t)
	ctx := context.Background()
	run, e := h.options.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: task.WorkspaceID, SwarmID: task.SwarmID, TaskID: &task.ID, AgentID: dev, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.options.Repository.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("done"), Result: nullablePointer(valuePointer(json.RawMessage(`{"cwd":"/private/recorded"}`)))}); e != nil {
		t.Fatal(e)
	}
	if _, e = h.options.Store.Writer.Exec(`UPDATE swarm_runs SET result_json='{' WHERE id=?`, run.ID); e != nil {
		t.Fatal(e)
	}
	if !h.StartVerification(task, dev) {
		t.Fatal("admission")
	}
	waitVerificationClosed(t, h, task.ID)
	row, e := h.options.Repository.GetTask(ctx, task.ID)
	if e != nil || row.Status != "blocked" {
		t.Fatal("read failure completed task", row, e)
	}
	board, e := h.options.Repository.ListBoard(ctx, task.SwarmID, nil, nil, 10)
	if e != nil || len(board) != 1 {
		t.Fatal(board, e)
	}
	if string(board[0].Meta) != `{"event":"verify_tree_mismatch"}` {
		t.Fatal(string(board[0].Meta))
	}
}
func TestActualVerificationControllerRecordedDirectoryMismatchHeldAndCloseFencesAdmission(t *testing.T) {
	h, task, dev := verifyingFixture(t)
	ctx := context.Background()
	run, e := h.options.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: task.WorkspaceID, SwarmID: task.SwarmID, TaskID: &task.ID, AgentID: dev, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.options.Repository.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("done"), Result: nullablePointer(valuePointer(json.RawMessage(`{"cwd":"/private/source-other-directory"}`)))}); e != nil {
		t.Fatal(e)
	}
	if !h.StartVerification(task, dev) {
		t.Fatal("admission")
	}
	waitVerificationClosed(t, h, task.ID)
	row, e := h.options.Repository.GetTask(ctx, task.ID)
	if e != nil || row.Status != "blocked" {
		t.Fatal(row, e)
	}
	if e = h.CloseContext(ctx); e != nil {
		t.Fatal(e)
	}
	if h.StartVerification(task, dev) {
		t.Fatal("closed host admitted background verifier")
	}
}

func TestActualVerifierAdmissionIsSynchronousAndGenerationOwned(t *testing.T) {
	h, task, dev := verifyingFixture(t)
	ctx := context.Background()
	unlock, e := h.options.Control.Operation(ctx, task.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	if !h.StartVerification(task, dev) {
		unlock()
		t.Fatal("initial admission")
	}
	if h.StartVerification(task, dev) {
		unlock()
		t.Fatal("duplicate background verifier admitted")
	}
	unlock()
	waitVerificationClosed(t, h, task.ID)
	if e = h.CloseContext(ctx); e != nil {
		t.Fatal(e)
	}
	if h.options.Control.IsVerifying(task.ID) {
		t.Fatal("closed controller kept generation")
	}
}
func TestConcreteParentCompletionRespectsDelegationAndUnfinishedSiblings(t *testing.T) {
	h, task, _ := verifyingFixture(t)
	ctx := context.Background()
	repo := h.options.Repository
	parent, e := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: task.ProjectID, SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, Title: "parent", Status: "in_progress", CreatedBy: task.CreatedBy, Labels: json.RawMessage(`[]`), DependsOn: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	sibling, e := repo.CreateTask(ctx, swarmrepo.NewTask{ProjectID: task.ProjectID, SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, Title: "sibling", Status: "todo", ParentTaskID: &parent.ID, CreatedBy: task.CreatedBy, Labels: json.RawMessage(`[]`), DependsOn: json.RawMessage(`[]`)})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = h.options.Store.Writer.Exec(`UPDATE swarm_tasks SET parent_task_id=?,status='done' WHERE id=?`, parent.ID, task.ID); e != nil {
		t.Fatal(e)
	}
	task, e = repo.GetTask(ctx, task.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateTask(ctx, parent.ID, swarmrepo.TaskPatch{Delegated: valuePointer(true)}); e != nil {
		t.Fatal(e)
	}
	h.completeParentIfDone(ctx, task)
	current, e := repo.GetTask(ctx, parent.ID)
	if e != nil || current.Status != "in_progress" {
		t.Fatal("unfinished sibling ignored", current, e)
	}
	if _, e = repo.UpdateTask(ctx, sibling.ID, swarmrepo.TaskPatch{Status: valuePointer("cancelled")}); e != nil {
		t.Fatal(e)
	}
	h.completeParentIfDone(ctx, task)
	current, e = repo.GetTask(ctx, parent.ID)
	if e != nil || current.Status != "done" {
		t.Fatal(current, e)
	}
	// A plain worker's in-progress task is not a delegated parent and must stay.
	if _, e = repo.UpdateTask(ctx, parent.ID, swarmrepo.TaskPatch{Status: valuePointer("in_progress"), Delegated: valuePointer(false)}); e != nil {
		t.Fatal(e)
	}
	h.completeParentIfDone(ctx, task)
	current, e = repo.GetTask(ctx, parent.ID)
	if e != nil || current.Status != "in_progress" {
		t.Fatal("plain parent auto-completed", current, e)
	}
}
