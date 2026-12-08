package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/swarmrepo"
	"testing"
)

func TestVerificationTreeKeepsRecordedBranchAndExecutionDirectoryTogether(t *testing.T) {
	expected, scratch := "/private/swarm/a/wt-p", "/private/swarm/a/work"
	branch, base := "swarm/a-p", "swarm/p/int"
	newBranch, newBase := "swarm/a-p-new", "swarm/p/int-new"
	for _, resolved := range []CWDInfo{{Path: scratch}, {Path: scratch, Branch: &newBranch, IntegrationBranch: &newBase}} {
		got := chooseVerificationTree(&expected, expected, branch, base, resolved)
		if got.Kind != verificationMerge || got.CWD != expected || got.Branch != branch || got.Integration != base {
			t.Fatal(got)
		}
	}
	if got := chooseVerificationTree(&scratch, expected, branch, base, CWDInfo{Path: expected, Branch: &branch, IntegrationBranch: &base}); got.Kind != verificationHold {
		t.Fatal(got)
	}
	for _, stored := range []*string{nil, valuePointer("   ")} {
		if got := chooseVerificationTree(stored, expected, branch, base, CWDInfo{Path: scratch}); got.Kind != verificationNoMerge {
			t.Fatal(got)
		}
	}
	if !verificationLookupUnreadable(errors.New("fixture failed read")) || verificationLookupUnreadable(nil) {
		t.Fatal("failed lookup collapsed into legacy missing provenance")
	}
}
func TestRecordedTaskCWDSelectsNewestDoneTaskOrPlanningAndPropagatesReadFailure(t *testing.T) {
	o, store := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	task, agent := verifyTaskFixture(t, o)
	add := func(kind, status, cwd, at string) {
		run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: task.WorkspaceID, SwarmID: task.SwarmID, ProjectID: &task.ProjectID, TaskID: &task.ID, AgentID: agent, Kind: kind, Trigger: "manual"})
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := json.Marshal(map[string]string{"cwd": cwd})
		if _, e = o.Repository.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: &status, Result: nullablePointer(valuePointer(json.RawMessage(raw)))}); e != nil {
			t.Fatal(e)
		}
		if _, e = store.Writer.Exec(`UPDATE swarm_runs SET enqueued_at=? WHERE id=?`, at, run.ID); e != nil {
			t.Fatal(e)
		}
	}
	if cwd, e := h.recordedTaskCWD(ctx, task, agent); e != nil || cwd != nil {
		t.Fatal(cwd, e)
	}
	add("task", "done", "/private/first", "2026-01-01T00:00:00Z")
	add("planning", "done", "/private/selected", "2026-01-02T00:00:00Z")
	add("fix", "done", "/private/not-fix", "2026-01-03T00:00:00Z")
	add("task", "error", "/private/not-failed", "2026-01-04T00:00:00Z")
	if cwd, e := h.recordedTaskCWD(ctx, task, agent); e != nil || cwd == nil || *cwd != "/private/selected" {
		t.Fatal(cwd, e)
	}
	// A poisoned selected source Value must propagate a read error; it is not
	// equivalent to a legacy task whose run had no recorded cwd.
	if _, e = store.Writer.Exec(`UPDATE swarm_runs SET result_json='{' WHERE swarm_id=? AND kind='planning'`, task.SwarmID); e != nil {
		t.Fatal(e)
	}
	if cwd, e := h.recordedTaskCWD(ctx, task, agent); e == nil || cwd != nil {
		t.Fatal("read failure permitted autocomplete", cwd, e)
	}
}
