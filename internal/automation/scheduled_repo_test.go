package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
	"strings"
	"sync"
	"testing"
)

func pointer[T any](v T) *T { return &v }
func scheduledFixture(t *testing.T) (*ScheduledTasksRepo, *state.Store) {
	t.Helper()
	s, e := featureTemplate.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	_, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private',?,?)`, t.TempDir(), chronotime.Now().RFC3339())
	if e != nil {
		t.Fatal(e)
	}
	return NewScheduledTasksRepo(s), s
}
func taskFixture(t *testing.T, r *ScheduledTasksRepo) ScheduledTask {
	t.Helper()
	v := DefaultScheduledTask("ws", "nightly")
	v.Prompt = "original"
	v.Schedule = json.RawMessage(`{"cadence":"interval","every_min":60}`)
	v.Destination = json.RawMessage(`{"type":"none"}`)
	x, e := r.Create(context.Background(), v)
	if e != nil {
		t.Fatal(e)
	}
	return x
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func kind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var v core.Error
	if !errors.As(e, &v) || v.Kind != k {
		t.Fatalf("want %v: %v", k, e)
	}
}

func TestScheduledCreateGetListEnabledAndWire(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	if v.ArmedAt == nil || *v.ArmedAt != v.CreatedAt || v.Timezone != "UTC" || !v.Enabled || v.ScheduleGeneration != 0 {
		t.Fatalf("defaults: %+v", v)
	}
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.Name != "nightly" || string(got.Schedule) != `{"cadence":"interval","every_min":60}` {
		t.Fatal(got)
	}
	_, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Enabled: pointer(false)})
	must(t, e)
	list, e := r.ListByWorkspace(ctx, "ws")
	must(t, e)
	if len(list) != 1 {
		t.Fatal(list)
	}
	on, e := r.ListEnabled(ctx)
	must(t, e)
	if len(on) != 0 {
		t.Fatal(on)
	}
	b, e := json.Marshal(v)
	must(t, e)
	if strings.Contains(string(b), "generation") {
		t.Fatal(string(b))
	}
	var obj map[string]any
	must(t, json.Unmarshal(b, &obj))
	if _, ok := obj["skill"]; !ok || obj["skill"] != nil {
		t.Fatal(obj)
	}
	_, e = r.Get(ctx, "missing")
	kind(t, e, core.NotFound)
}
func TestScheduledPatchNullGenerationsAndAtomicNext(t *testing.T) {
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	v, e := r.Update(ctx, v.ID, ScheduledTaskPatch{Skill: pointer(pointer("db-mysql"))})
	must(t, e)
	if v.Skill == nil || *v.Skill != "db-mysql" {
		t.Fatal(v)
	}
	armed := *v.ArmedAt
	v, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Name: pointer("renamed"), Skill: pointer[*string](nil), Enabled: pointer(false)})
	must(t, e)
	if v.Name != "renamed" || v.Skill != nil || v.Enabled || v.ScheduleGeneration != 0 || v.AdmissionGeneration != 1 || *v.ArmedAt != armed {
		t.Fatal(v)
	}
	calls := 0
	v, e = r.UpdateWithNextRun(ctx, v.ID, ScheduledTaskPatch{Enabled: pointer(true)}, func(n ScheduledTask) *string {
		calls++
		if n.Enabled != true || n.Name != "renamed" {
			t.Error(n)
		}
		return pointer("next")
	})
	must(t, e)
	if calls != 1 || v.ScheduleGeneration != 0 || v.AdmissionGeneration != 2 || v.NextRunAt == nil || *v.NextRunAt != "next" {
		t.Fatal(v, calls)
	}
	_, e = s.Writer.Exec(`CREATE TRIGGER fail_task_edit BEFORE UPDATE OF next_run_at ON scheduled_tasks BEGIN SELECT RAISE(ABORT,'private failure'); END`)
	must(t, e)
	_, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Name: pointer("must rollback")})
	if e == nil {
		t.Fatal("accepted trigger")
	}
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.Name != "renamed" {
		t.Fatal(got)
	}
}
func TestScheduledTimingGenerationOnceAndStaleSettlement(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	ok, e := r.SettleGeneration(ctx, v.ID, 0, pointer("cursor"), "ok", pointer("next"))
	must(t, e)
	if !ok {
		t.Fatal("not settled")
	}
	spec := json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T10:00:00Z"}`)
	n, e := r.Update(ctx, v.ID, ScheduledTaskPatch{Schedule: &spec})
	must(t, e)
	if n.ScheduleGeneration != 1 || n.AdmissionGeneration != 1 || n.LastRunAt != nil || n.NextRunAt != nil {
		t.Fatal(n)
	}
	ok, e = r.SettleGeneration(ctx, v.ID, 0, pointer("stale"), "error", nil)
	must(t, e)
	if ok {
		t.Fatal("old generation won")
	}
	must(t, r.SetLastStatus(ctx, v.ID, "error"))
	n, e = r.Get(ctx, v.ID)
	must(t, e)
	if n.LastRunAt != nil || n.LastStatus == nil || *n.LastStatus != "error" {
		t.Fatal(n)
	}
	// Value object order does not change the generation; integer versus float does.
	same := json.RawMessage(`{"run_at":"2000-01-01T10:00:00Z","cadence":"once"}`)
	n, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Schedule: &same})
	must(t, e)
	if n.ScheduleGeneration != 1 {
		t.Fatal(n)
	}
}
func TestScheduledAdmissionRollbackReplayAndManualDisabled(t *testing.T) {
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	_, e := s.Writer.Exec(`CREATE TRIGGER fail_admit BEFORE INSERT ON scheduled_task_runs BEGIN SELECT RAISE(ABORT,'private failure'); END`)
	must(t, e)
	_, e = r.AdmitRun(ctx, v, "schedule")
	if e == nil {
		t.Fatal("accepted trigger")
	}
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if got.AdmissionGeneration != 0 {
		t.Fatal(got)
	}
	_, e = s.Writer.Exec(`DROP TRIGGER fail_admit`)
	must(t, e)
	run, e := r.AdmitRun(ctx, v, "schedule")
	must(t, e)
	_, e = r.AdmitRun(ctx, v, "manual")
	kind(t, e, core.Conflict)
	must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "ok"}))
	_, e = r.AdmitRun(ctx, v, "schedule")
	kind(t, e, core.Conflict)
	n, e := r.Update(ctx, v.ID, ScheduledTaskPatch{Enabled: pointer(false)})
	must(t, e)
	_, e = r.AdmitRun(ctx, n, "schedule")
	kind(t, e, core.Conflict)
	_, e = r.AdmitRun(ctx, n, "manual")
	must(t, e)
}
func TestScheduledConcurrentAdmissionSingleWinner(t *testing.T) {
	r, _ := scheduledFixture(t)
	v := taskFixture(t, r)
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, e := r.AdmitRun(context.Background(), v, "schedule"); results <- e }()
	}
	wg.Wait()
	close(results)
	wins := 0
	for e := range results {
		if e == nil {
			wins++
		} else {
			kind(t, e, core.Conflict)
		}
	}
	if wins != 1 {
		t.Fatal(wins)
	}
}
func TestScheduledSnapshotPreservesDefinitionEpochsAndRejectsInvalid(t *testing.T) {
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	spec := json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T10:00:00Z"}`)
	v, e := r.Update(ctx, v.ID, ScheduledTaskPatch{Schedule: &spec})
	must(t, e)
	run, e := r.AdmitRun(ctx, v, "schedule")
	must(t, e)
	_, e = r.Update(ctx, v.ID, ScheduledTaskPatch{Name: pointer("changed"), Prompt: pointer("changed"), AttachProof: pointer(true)})
	must(t, e)
	n, e := r.GetRunTaskSnapshot(ctx, run.ID)
	must(t, e)
	if n.Name != v.Name || n.Prompt != v.Prompt || n.ScheduleGeneration != 1 || n.AdmissionGeneration != 1 || n.AttachProof {
		t.Fatal(n)
	}
	b, e := json.Marshal(run)
	must(t, e)
	if strings.Contains(string(b), "admitted_task_json") {
		t.Fatal(string(b))
	}
	var valid string
	must(t, s.Reader.QueryRow(`SELECT admitted_task_json FROM scheduled_task_runs WHERE id=?`, run.ID).Scan(&valid))
	var obj map[string]json.RawMessage
	must(t, json.Unmarshal([]byte(valid), &obj))
	invalid := []string{"{", "{}", "null"}
	for _, key := range []string{"id", "workspace_id"} {
		var m map[string]json.RawMessage
		must(t, json.Unmarshal([]byte(valid), &m))
		var task map[string]json.RawMessage
		must(t, json.Unmarshal(m["task"], &task))
		task[key] = json.RawMessage(`"unrelated"`)
		b, e := json.Marshal(task)
		must(t, e)
		m["task"] = b
		b, e = json.Marshal(m)
		must(t, e)
		invalid = append(invalid, string(b))
	}
	invalid = append(invalid, strings.Replace(valid, `"version":1`, `"version":2`, 1))
	for _, k := range []string{"version", "schedule_generation", "admission_generation"} {
		var m map[string]json.RawMessage
		must(t, json.Unmarshal([]byte(valid), &m))
		m[k] = json.RawMessage("-1")
		b, e := json.Marshal(m)
		must(t, e)
		invalid = append(invalid, string(b))
		delete(m, k)
		b, e = json.Marshal(m)
		must(t, e)
		invalid = append(invalid, string(b))
	}
	for _, raw := range invalid {
		_, e = s.Writer.Exec(`UPDATE scheduled_task_runs SET admitted_task_json=? WHERE id=?`, raw, run.ID)
		must(t, e)
		_, e = r.GetRunTaskForRecovery(ctx, run.ID)
		if e == nil {
			t.Fatal("accepted", raw)
		}
	}
}
func TestScheduledLegacyRecoveryOnlyUnchanged(t *testing.T) {
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	run, e := r.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "schedule"})
	must(t, e)
	_, e = r.GetRunTaskSnapshot(ctx, run.ID)
	if e == nil || !strings.Contains(e.Error(), "legacy") {
		t.Fatal(e)
	}
	n, e := r.GetRunTaskForRecovery(ctx, run.ID)
	must(t, e)
	if n.ID != v.ID {
		t.Fatal(n)
	}
	must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "ok", Delivered: true, ReportHash: pointer("legacy")}))
	hash, e := r.LastOKReportHash(ctx, v.ID, "other", v.Destination)
	must(t, e)
	if hash != nil {
		t.Fatal("legacy delivery baseline", hash)
	}
	_, e = s.Writer.Exec(`UPDATE scheduled_tasks SET updated_at='2999-01-01T00:00:00Z' WHERE id=?`, v.ID)
	must(t, e)
	_, e = r.GetRunTaskForRecovery(ctx, run.ID)
	if e == nil || !strings.Contains(e.Error(), "changed since") {
		t.Fatal(e)
	}
}
func TestScheduledFinishKeepsSessionWorkflowAndAttempts(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	run, e := r.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	must(t, r.SetRunSession(ctx, run.ID, "sess"))
	must(t, r.SetRunWorkflowRun(ctx, run.ID, "child"))
	must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "error", Summary: "failed", ReportPath: pointer("/private/report.md"), ReportRel: pointer("report.md")}))
	got, e := r.GetRun(ctx, run.ID)
	must(t, e)
	if got.SessionID == nil || *got.SessionID != "sess" || got.WorkflowRunID == nil || *got.WorkflowRunID != "child" || got.Attempts != 1 || got.FinishedAt == nil || got.Summary != "failed" {
		t.Fatal(got)
	}
	// Terminal CAS: a trailing FinishRun must not overwrite an already-finished run.
	must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "ok", SessionID: pointer("other"), Attempts: 2}))
	got, e = r.GetRun(ctx, run.ID)
	must(t, e)
	if got.Status != "error" || *got.SessionID != "sess" || got.Attempts != 1 {
		t.Fatal(got)
	}
	// On a fresh running run, explicit SessionID and Attempts override pre-populated session and clamp.
	run2, e := r.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	must(t, r.SetRunSession(ctx, run2.ID, "sess"))
	must(t, r.FinishRun(ctx, run2.ID, FinishRun{Status: "ok", SessionID: pointer("other"), Attempts: 2}))
	got2, e := r.GetRun(ctx, run2.ID)
	must(t, e)
	if got2.Status != "ok" || got2.SessionID == nil || *got2.SessionID != "other" || got2.Attempts != 2 {
		t.Fatal(got2)
	}
}
func TestScheduledNotificationBaselineDeliveryAndDestination(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	for _, test := range []struct {
		delivered, skipped bool
		deliveryError      *string
		want               bool
	}{{true, false, nil, true}, {false, false, pointer("send failed"), false}, {true, false, pointer("attachment failed"), true}, {false, true, nil, true}, {false, false, nil, false}} {
		run, e := r.AdmitRun(ctx, v, "manual")
		must(t, e)
		must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "ok", ReportHash: pointer("same"), Delivered: test.delivered, SkippedDelivery: test.skipped, DeliveryError: test.deliveryError}))
		got, e := r.LastOKReportHash(ctx, v.ID, "next", v.Destination)
		must(t, e)
		if (got != nil) != test.want {
			t.Fatal(test, got)
		}
		changed := json.RawMessage(`{"type":"email","to":"private@example.invalid"}`)
		got, e = r.LastOKReportHash(ctx, v.ID, "next", changed)
		must(t, e)
		if got != nil {
			t.Fatal(got)
		}
	}
}
func TestScheduledPruneRetainsOtherTaskReportOwnership(t *testing.T) {
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	other := taskFixture(t, r)
	for i, id := range []string{v.ID, v.ID, other.ID} {
		run, e := r.CreateRun(ctx, NewRun{TaskID: id, WorkspaceID: "ws", Trigger: "manual"})
		must(t, e)
		must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "ok", ReportPath: pointer("/private/shared.md")}))
		_, e = s.Writer.Exec(`UPDATE scheduled_task_runs SET started_at=? WHERE id=?`, string(rune('1'+i)), run.ID)
		must(t, e)
	}
	paths, e := r.PruneRuns(ctx, v.ID, 1)
	must(t, e)
	if len(paths) != 0 {
		t.Fatal(paths)
	}
	paths, e = r.PruneRuns(ctx, v.ID, 0)
	must(t, e)
	if len(paths) != 0 {
		t.Fatal(paths)
	}
	paths, e = r.PruneRuns(ctx, other.ID, -1)
	must(t, e)
	if len(paths) != 1 || paths[0] != "/private/shared.md" {
		t.Fatal(paths)
	}
}
func TestScheduledReapKeepsWorkflowHandoffAndDeleteCascades(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	run, e := r.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "schedule"})
	must(t, e)
	handoff, e := r.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "manual"})
	must(t, e)
	must(t, r.SetRunWorkflowRun(ctx, handoff.ID, "child"))
	n, e := r.ReapRunning(ctx)
	must(t, e)
	if n != 1 {
		t.Fatal(n)
	}
	got, e := r.GetRun(ctx, run.ID)
	must(t, e)
	if got.Status != "error" || got.Error == nil || *got.Error != "interrupted by daemon restart" {
		t.Fatal(got)
	}
	live, e := r.ListRunningWorkflowHandoffs(ctx)
	must(t, e)
	if len(live) != 1 || live[0].ID != handoff.ID {
		t.Fatal(live)
	}
	runs, e := r.ListRuns(ctx, v.ID, 0)
	must(t, e)
	if len(runs) != 1 {
		t.Fatal(runs)
	}
	must(t, r.Delete(ctx, v.ID))
	_, e = r.Get(ctx, v.ID)
	kind(t, e, core.NotFound)
	runs, e = r.ListRuns(ctx, v.ID, 100)
	must(t, e)
	if len(runs) != 0 {
		t.Fatal(runs)
	}
}
func TestScheduledReportOwnershipQueryUsesIndex(t *testing.T) {
	_, s := scheduledFixture(t)
	rows, e := s.Reader.Query(`EXPLAIN QUERY PLAN SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE report_path=?)`, "/private/report.md")
	must(t, e)
	defer rows.Close()
	found := false
	for rows.Next() {
		var a, b, c int
		var d string
		must(t, rows.Scan(&a, &b, &c, &d))
		found = found || strings.Contains(d, "SEARCH scheduled_task_runs")
	}
	must(t, rows.Err())
	if !found {
		t.Fatal("report ownership scans history")
	}
}

func TestScheduledPruneKeepsRecentAndReturnsSortedUnownedPaths(t *testing.T) {
	r, s := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	for i := 0; i < 5; i++ {
		run, e := r.CreateRun(ctx, NewRun{TaskID: v.ID, WorkspaceID: "ws", Trigger: "schedule"})
		must(t, e)
		must(t, r.FinishRun(ctx, run.ID, FinishRun{Status: "ok", ReportPath: pointer(fmt.Sprintf("/private/%d.md", i))}))
		_, e = s.Writer.Exec(`UPDATE scheduled_task_runs SET started_at=? WHERE id=?`, fmt.Sprintf("2026-10-0%dT00:00:00Z", i+1), run.ID)
		must(t, e)
	}
	paths, e := r.PruneRuns(ctx, v.ID, 2)
	must(t, e)
	if len(paths) != 3 || paths[0] != "/private/0.md" || paths[2] != "/private/2.md" {
		t.Fatal(paths)
	}
	runs, e := r.ListRuns(ctx, v.ID, 100)
	must(t, e)
	if len(runs) != 2 {
		t.Fatal(runs)
	}
}
