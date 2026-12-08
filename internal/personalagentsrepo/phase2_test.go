package personalagentsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"strings"
	"testing"
)

func newTestAgent(t *testing.T, r *Repo) PersonalAgent {
	t.Helper()
	a, e := r.Create(context.Background(), NewPersonalAgentDefaults("ws", "Agent"))
	if e != nil {
		t.Fatal(e)
	}
	return a
}
func TestSourceSchedulesIndependentCursorsRearmingAndRetry(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	in := NewAgentSchedule{AgentID: a.ID, Schedule: json.RawMessage(`{"cadence":"daily","at":"09:00"}`), Timezone: "UTC", Directive: "recap", Enabled: true}
	first, e := r.CreateSchedule(ctx, in)
	if e != nil || first.ArmedAt == nil || first.Permission != "directed" {
		t.Fatal(first, e)
	}
	second, e := r.CreateScheduleOnce(ctx, in, ptr("retry-key"), "read_only")
	if e != nil {
		t.Fatal(e)
	}
	replay, e := r.CreateScheduleOnce(ctx, in, ptr("retry-key"), "read_only")
	if e != nil || replay.ID != second.ID {
		t.Fatal(replay, e)
	}
	in.Enabled = false
	replay, e = r.CreateScheduleOnce(ctx, in, ptr("retry-key"), "read_only")
	if e != nil || !replay.Enabled {
		t.Fatal("source retry ignores changed enabled", replay, e)
	}
	in.Directive = "changed"
	_, e = r.CreateScheduleOnce(ctx, in, ptr("retry-key"), "read_only")
	kind(t, e, core.Conflict)
	for _, key := range []string{"", strings.Repeat("x", 129), "é"} {
		_, e = r.CreateScheduleOnce(ctx, in, &key, "directed")
		kind(t, e, core.Invalid)
	}
	if e = r.SetScheduleRuntime(ctx, first.ID, ptr("2026-01-01T09:00:00Z"), ptr("tomorrow")); e != nil {
		t.Fatal(e)
	}
	got, e := r.GetSchedule(ctx, second.ID)
	if e != nil || got.LastRunAt != nil {
		t.Fatal("cursors coupled", got, e)
	}
	captured, e := r.GetSchedule(ctx, first.ID)
	if e != nil {
		t.Fatal(e)
	}
	changed, e := r.UpdateSchedule(ctx, first.ID, AgentSchedulePatch{Directive: ptr("new directive")})
	if e != nil || changed.ScheduleGeneration != captured.ScheduleGeneration || changed.AdmissionGeneration <= captured.AdmissionGeneration {
		t.Fatal(changed, e)
	}
	settled, e := r.SettleCapturedSchedule(ctx, captured, "later", nil)
	if e != nil || !settled {
		t.Fatal("directive edit must not invalidate occurrence settlement", settled, e)
	}
	changed, e = r.UpdateSchedule(ctx, first.ID, AgentSchedulePatch{Schedule: ptr(json.RawMessage(`{"cadence":"once"}`)), RearmAt: ptr("rearmed"), ResetOnce: true})
	if e != nil || changed.LastRunAt != nil || changed.ArmedAt == nil || *changed.ArmedAt != "rearmed" {
		t.Fatal(changed, e)
	}
	settled, e = r.SettleCapturedSchedule(ctx, captured, "stale", nil)
	if e != nil || settled {
		t.Fatal("retimed generation settled", settled, e)
	}
	if e = r.RearmSchedule(ctx, second.ID, "one", true); e != nil {
		t.Fatal(e)
	}
	if e = r.RearmAgentSchedules(ctx, a.ID, "two"); e != nil {
		t.Fatal(e)
	}
	rows, e := r.ListSchedules(ctx, a.ID)
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	pairs, e := r.ListEnabledSchedules(ctx)
	if e != nil || len(pairs) != 2 {
		t.Fatal(pairs, e)
	}
	if e = r.SetSchedulePermission(ctx, second.ID, "bad"); e == nil {
		t.Fatal("invalid permission accepted")
	}
	if e = r.SetSchedulePermission(ctx, second.ID, "directed"); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Update(ctx, a.ID, PersonalAgentPatch{Enabled: ptr(false)}); e != nil {
		t.Fatal(e)
	}
	pairs, e = r.ListEnabledSchedules(ctx)
	if e != nil || len(pairs) != 0 {
		t.Fatal(pairs, e)
	}
	if e = r.DeleteSchedule(ctx, first.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.GetSchedule(ctx, first.ID)
	kind(t, e, core.NotFound)
}
func TestSourceRunSettlementFeedPruningAndDeliveryBaseline(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	run, e := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: "ws", Trigger: "manual"})
	if e != nil || run.Status != "running" || run.Mode != "directed" || run.Attempts != 1 {
		t.Fatal(run, e)
	}
	if e = r.SetRunSession(ctx, run.ID, "visible-session"); e != nil {
		t.Fatal(e)
	}
	if e = r.FinishRun(ctx, run.ID, FinishAgentRun{Status: "error", Summary: "failure", Attempts: -1}); e != nil {
		t.Fatal(e)
	}
	run, e = r.GetRun(ctx, run.ID)
	if e != nil || run.SessionID == nil || *run.SessionID != "visible-session" || run.Attempts != 1 {
		t.Fatal(run, e)
	}
	active, e := r.CreateRunConfigured(ctx, "reserved-run", NewAgentRun{AgentID: a.ID, WorkspaceID: "ws", Trigger: "schedule"}, "scheduled", true, ptr("goal"))
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetRunMode(ctx, active.ID, "proactive", true, ptr("goal")); e != nil {
		t.Fatal(e)
	}
	long := strings.Repeat("界", 400)
	if _, e = s.Writer.Exec(`UPDATE personal_agent_runs SET summary=? WHERE id=?`, long, active.ID); e != nil {
		t.Fatal(e)
	}
	now, e := r.RunningRun(ctx, a.ID)
	if e != nil || now == nil || len([]rune(now.Summary)) != 281 {
		t.Fatal(now, e)
	}
	feed, e := r.ListRunsForFeed(ctx, a.ID, 0)
	if e != nil || len(feed) != 1 || len([]rune(feed[0].Summary)) != 281 {
		t.Fatal(feed, e)
	}
	all, e := r.ListRuns(ctx, a.ID, 10)
	if e != nil || len(all) != 2 || all[0].Summary != long {
		t.Fatal(all, e)
	}
	count, e := r.CountRunsSince(ctx, a.ID, "proactive", "0000")
	if e != nil || count != 1 {
		t.Fatal(count, e)
	}
	counts, e := r.CountProactiveRunsSince(ctx, []string{a.ID, "missing"}, "0000")
	if e != nil || counts[a.ID] != 1 || len(counts) != 1 {
		t.Fatal(counts, e)
	}
	n, e := r.ReapRunning(ctx)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	now, e = r.RunningRun(ctx, a.ID)
	if e != nil || now != nil {
		t.Fatal(now, e)
	}
	// FinishRun enforces terminal CAS, so each delivery-baseline scenario settles a fresh running run.
	okRun, e := r.CreateRunConfigured(ctx, "baseline-run-1", NewAgentRun{AgentID: a.ID, WorkspaceID: "ws", Trigger: "manual"}, "directed", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.FinishRun(ctx, okRun.ID, FinishAgentRun{Status: "ok", ReportHash: ptr("baseline"), Delivered: true, ReportPath: ptr("/private/unread-report")}); e != nil {
		t.Fatal(e)
	}
	hash, e := r.LastOKReportHash(ctx, a.ID, "exclude-nothing")
	if e != nil || hash == nil || *hash != "baseline" {
		t.Fatal(hash, e)
	}
	failedDeliveryRun, e := r.CreateRunConfigured(ctx, "baseline-run-2", NewAgentRun{AgentID: a.ID, WorkspaceID: "ws", Trigger: "manual"}, "directed", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.FinishRun(ctx, failedDeliveryRun.ID, FinishAgentRun{Status: "ok", ReportHash: ptr("failed-delivery"), DeliveryError: ptr("failed")}); e != nil {
		t.Fatal(e)
	}
	hash, e = r.LastOKReportHash(ctx, a.ID, "none")
	if e != nil || hash != nil {
		t.Fatal("failed delivery must invalidate baseline", hash, e)
	}
	if e = r.SetChatSession(ctx, a.ID, ptr("chat")); e != nil {
		t.Fatal(e)
	}
	paths, e := r.PruneRuns(ctx, a.ID, 0)
	if e != nil || len(paths) != 1 || paths[0] != "/private/unread-report" {
		t.Fatal(paths, e)
	}
	paths, e = r.ResetAgent(ctx, a.ID)
	if e != nil || len(paths) != 0 {
		t.Fatal(paths, e)
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil || a.ChatSessionID != nil {
		t.Fatal(a, e)
	}
}
