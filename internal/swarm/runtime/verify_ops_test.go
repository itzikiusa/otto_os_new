package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func concreteVerifyOps(t *testing.T) (*verificationOps, swarmrepo.SwarmGoal) {
	t.Helper()
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	task, devID := verifyTaskFixture(t, o)
	dev, e := o.Repository.GetAgent(ctx, devID)
	if e != nil {
		t.Fatal(e)
	}
	task, e = o.Repository.UpdateTask(ctx, task.ID, swarmrepo.TaskPatch{Status: valuePointer("verifying"), AssigneeAgentID: nullablePointer(&dev.ID)})
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Repository.SetSwarmStatus(ctx, task.SwarmID, "active"); e != nil {
		t.Fatal(e)
	}
	row, e := o.Repository.GetSwarm(ctx, task.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	project, e := o.Repository.GetProject(ctx, task.ProjectID)
	if e != nil {
		t.Fatal(e)
	}
	goal, e := o.Repository.CreateGoal(ctx, swarmrepo.NewGoal{SwarmID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: &project.ID, TaskID: &task.ID, Kind: "explicit", Title: "goal", Blocking: true, CreatedBy: task.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	return &verificationOps{host: h, swarm: row, project: project, task: task, leader: dev, dev: dev, cancel: control.Detached(), agentBranch: "private-agent", integrationBranch: "private-base"}, goal
}
func TestConcreteVerifyOpsRealPersistenceBoardAndCancelAuthority(t *testing.T) {
	ops, goal := concreteVerifyOps(t)
	ctx := context.Background()
	verdict := swarm.ParseVerdict(`{"target_met":true,"summary":"actual","findings":[{"z":8.016964310355091e-172,"a":1.0}]}`)
	if verdict == nil {
		t.Fatal("fixture")
	}
	ops.Record(ctx, goal, "passed", 2, verdict)
	row, e := ops.host.options.Repository.GetGoal(ctx, goal.ID)
	if e != nil || row.Status != "passed" || row.Iterations != 2 {
		t.Fatal(row, e)
	}
	var stored string
	if e = ops.host.options.Store.Reader.QueryRowContext(ctx, `SELECT verdict_json FROM swarm_goals WHERE id=?`, goal.ID).Scan(&stored); e != nil || !strings.Contains(stored, `"z":8.016964310355092e-172,"a":1.0`) {
		t.Fatal(stored, e)
	}
	ops.PostVerdict(ctx, goal, *verdict)
	messages, e := ops.host.options.Repository.ListBoard(ctx, ops.swarm.ID, nil, nil, 10)
	if e != nil || len(messages) != 1 || messages[0].Kind != "verify" {
		t.Fatal(messages, e)
	}
	if e = ops.host.options.Store.Reader.QueryRowContext(ctx, `SELECT meta_json FROM swarm_messages WHERE id=?`, messages[0].ID).Scan(&stored); e != nil || !strings.Contains(stored, `"z":8.016964310355092e-172,"a":1.0`) {
		t.Fatal(stored, e)
	}
	// A human reassignment wins over the controller's captured developer.
	if _, e = ops.host.options.Repository.UpdateTask(ctx, ops.task.ID, swarmrepo.TaskPatch{AssigneeAgentID: nullablePointer[string](nil)}); e != nil {
		t.Fatal(e)
	}
	ops.RecordIterations(ctx, goal, 9)
	if !ops.cancel.Cancelled() {
		t.Fatal("stale controller not signalled")
	}
	row, e = ops.host.options.Repository.GetGoal(ctx, goal.ID)
	if e != nil || row.Iterations != 2 {
		t.Fatal("stale controller wrote goal", row, e)
	}
}
func TestConcreteVerifyOpsActualMergeErrorAndEscalationNeverFakeSuccess(t *testing.T) {
	ops, goal := concreteVerifyOps(t)
	ctx := context.Background()
	if status := ops.MergeBack(ctx); status != "error" {
		t.Fatal("branchless project manufactured merge", status)
	}
	ops.Escalate(ctx, goal, "required verification produced no verdict")
	messages, e := ops.host.options.Repository.ListBoard(ctx, ops.swarm.ID, nil, nil, 10)
	if e != nil || len(messages) != 2 {
		t.Fatal(messages, e)
	}
	seen := map[string]bool{}
	for _, m := range messages {
		seen[m.Kind] = true
		var meta map[string]json.RawMessage
		if e = json.Unmarshal(m.Meta, &meta); e != nil {
			t.Fatal(e)
		}
	}
	if !seen["concern"] || !seen["escalation"] {
		t.Fatal(seen)
	}
}
func TestConcreteVerifyGoalBudgetStopsBeforeActualAgentAttempt(t *testing.T) {
	ops, goal := concreteVerifyOps(t)
	ctx := context.Background()
	if _, e := ops.host.options.Repository.UpdateSwarm(ctx, ops.swarm.ID, swarmrepo.SwarmPatch{MaxTotalRuns: nullablePointer(valuePointer(int64(0)))}); e != nil {
		t.Fatal(e)
	}
	if verdict := ops.VerifyGoal(ctx, goal, 1); verdict != nil || !ops.Cancelled() {
		t.Fatal(verdict, ops.Cancelled())
	}
	runs, e := ops.host.options.Repository.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &ops.swarm.ID})
	if e != nil || len(runs) != 0 {
		t.Fatal("budget gate reached create", runs, e)
	}
	if outcome := ops.RequestFix(ctx, goal, swarm.Verdict{}); outcome != swarm.FixFailed {
		t.Fatal(outcome)
	}
}
