package personalagentsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"reflect"
	"testing"
)

func TestSourceAutonomyDefaultsTypedDecodeCacheAndIsolation(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	cfg, e := r.Autonomy(ctx, a.ID)
	if e != nil || cfg.Proactive.Enabled || cfg.Proactive.RunsPerDay != 4 || cfg.Proactive.MaxMinutes != 15 || cfg.Goals == nil || cfg.Rules == nil {
		t.Fatal(cfg, e)
	}
	for _, raw := range []string{`{}`, `[]`, `{"proactive":{}}`} {
		var v AgentAutonomy
		if e = json.Unmarshal([]byte(raw), &v); e != nil || !reflect.DeepEqual(v, DefaultAgentAutonomy()) {
			t.Fatal(raw, v, e)
		}
	}
	var goal StandingGoal
	if e = json.Unmarshal([]byte(`{}`), &goal); e != nil || !goal.Enabled {
		t.Fatal(goal, e)
	}
	for _, raw := range []string{`{"proactive":null}`, `{"proactive":{"runs_per_day":-1}}`, `{"goals":[{"enabled":null}]}`, `{"rules":[{"enforce":{"terms":[1]}}]}`} {
		var v AgentAutonomy
		if json.Unmarshal([]byte(raw), &v) == nil {
			t.Fatal("typed source config accepted", raw)
		}
	}
	cfg.Proactive.Enabled = true
	cfg.Goals = append(cfg.Goals, StandingGoal{ID: "g", Text: "Watch CI", Enabled: true})
	cfg.Rules = append(cfg.Rules, AgentRule{ID: "r", Text: "Ask before prod", Enforce: &RuleEnforcement{Kind: "approval", Terms: []string{"prod"}}})
	if e = r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	other := New(s)
	got, e := other.Autonomy(ctx, a.ID)
	if e != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatal(got, e)
	}
	got.Goals[0].Text = "mutated caller copy"
	got.Rules[0].Enforce.Terms[0] = "mutated"
	got, e = r.Autonomy(ctx, a.ID)
	if e != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatal("cache owns deep copy", got, e)
	}
	if _, e = s.Writer.Exec(`UPDATE personal_agent_autonomy SET config_json='{}' WHERE agent_id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e = other.Autonomy(ctx, a.ID)
	if e != nil || !got.Proactive.Enabled {
		t.Fatal("source cached read unexpectedly reread SQL", got, e)
	}
	pro, e := r.ListProactive(ctx)
	if e != nil || len(pro) != 0 {
		t.Fatal("source set scan uses live SQL, not per-agent cache", pro, e)
	}
	if e = r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	pro, e = r.ListProactive(ctx)
	if e != nil || len(pro) != 1 || pro[0].Agent.ID != a.ID || !reflect.DeepEqual(pro[0].Autonomy, cfg) {
		t.Fatal(pro, e)
	}
	_, isolated := privateRepo(t)
	got, e = isolated.Autonomy(ctx, a.ID)
	if e != nil || !reflect.DeepEqual(got, DefaultAgentAutonomy()) {
		t.Fatal("database cache leaked", got, e)
	}
	if e = r.Delete(ctx, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e = r.Autonomy(ctx, a.ID)
	if e != nil || !reflect.DeepEqual(got, DefaultAgentAutonomy()) {
		t.Fatal(got, e)
	}
}
func TestSourceCapturedScheduleAdmissionConsumesWithoutFiringAndFencesStaleScans(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	s, e := r.CreateSchedule(ctx, NewAgentSchedule{AgentID: a.ID, Schedule: json.RawMessage(`{"cadence":"once"}`), Timezone: "UTC", Directive: "once", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.AdmitCapturedRun(ctx, "reserved", a, &s, "schedule", "scheduled", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	live, e := r.GetSchedule(ctx, s.ID)
	if e != nil || live.LastRunAt != nil || !live.Enabled || live.AdmissionGeneration != s.AdmissionGeneration+1 {
		t.Fatal("admission fired occurrence", live, e)
	}
	_, e = r.AdmitCapturedRun(ctx, "replay", a, &s, "schedule", "scheduled", false, nil)
	kind(t, e, core.Conflict)
	if e = r.FinishRun(ctx, run.ID, FinishAgentRun{Status: "ok"}); e != nil {
		t.Fatal(e)
	}
	fresh, e := r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.AdmitCapturedRun(ctx, "claimed-again", fresh, &s, "schedule", "scheduled", false, nil)
	kind(t, e, core.Conflict)
	changed, e := r.UpdateSchedule(ctx, s.ID, AgentSchedulePatch{Directive: ptr("new text")})
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.AdmitCapturedRun(ctx, "new-occurrence", fresh, &changed, "schedule", "scheduled", false, nil)
	if e != nil {
		t.Fatal(e)
	}
	ok, e := r.SettleCapturedSchedule(ctx, s, "finished", nil)
	if e != nil || !ok {
		t.Fatal("content edit lost settlement", ok, e)
	}
	if e = r.FinishRun(ctx, "new-occurrence", FinishAgentRun{Status: "ok"}); e != nil {
		t.Fatal(e)
	}
	paused, e := r.Update(ctx, a.ID, PersonalAgentPatch{Enabled: ptr(false)})
	if e != nil {
		t.Fatal(e)
	}
	now, e := r.GetSchedule(ctx, s.ID)
	if e != nil || now.Enabled {
		t.Fatal(now, e)
	}
	_, e = r.AdmitCapturedRun(ctx, "manual-paused", paused, &s, "manual", "directed", false, nil)
	if e != nil {
		t.Fatal("manual borrows paused/spent schedule without claiming", e)
	}
	if e = r.FinishRun(ctx, "manual-paused", FinishAgentRun{Status: "ok"}); e != nil {
		t.Fatal(e)
	}
	paused, e = r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.AdmitCapturedRun(ctx, "disabled-auto", paused, &now, "schedule", "scheduled", false, nil)
	kind(t, e, core.Conflict)
}
func TestSourceProactiveClaimReleaseBudgetAndNewerGoalStamp(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	cfg := DefaultAgentAutonomy()
	cfg.Proactive.Enabled = true
	cfg.Proactive.RunsPerDay = 1
	cfg.Goals = append(cfg.Goals, StandingGoal{ID: "g", Text: "Watch CI", Enabled: true, LastRunAt: ptr("previous")})
	if e := r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	a, e := r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.AdmitCapturedRun(ctx, "proactive", a, nil, "proactive", "proactive", true, ptr("g"))
	if e != nil || run.ProactiveStamp == nil || run.ProactiveStamp.Previous == nil || *run.ProactiveStamp.Previous != "previous" {
		t.Fatal(run, e)
	}
	stamp := *run.ProactiveStamp
	persisted, e := r.GetRun(ctx, run.ID)
	if e != nil || persisted.ProactiveStamp != nil {
		t.Fatal("ephemeral stamp persisted", persisted, e)
	}
	ok, e := r.ReleaseUnstartedProactiveGoal(ctx, run.ID, a.ID, "g", stamp)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	cfg, e = r.Autonomy(ctx, a.ID)
	if e != nil || cfg.Goals[0].LastRunAt == nil || *cfg.Goals[0].LastRunAt != "previous" {
		t.Fatal(cfg, e)
	}
	counts, e := r.CountProactiveRunsSince(ctx, []string{a.ID}, "0000")
	if e != nil || counts[a.ID] != 0 {
		t.Fatal(counts, e)
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	second, e := r.AdmitCapturedRun(ctx, "second", a, nil, "proactive", "proactive", true, ptr("g"))
	if e != nil {
		t.Fatal(e)
	}
	cfg, e = r.Autonomy(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	cfg.Goals[0].LastRunAt = ptr("newer")
	cfg.Rules = append(cfg.Rules, AgentRule{Text: "keep new rule"})
	if e = r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	ok, e = r.ReleaseUnstartedProactiveGoal(ctx, second.ID, a.ID, "g", *second.ProactiveStamp)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	cfg, e = r.Autonomy(ctx, a.ID)
	if e != nil || *cfg.Goals[0].LastRunAt != "newer" || len(cfg.Rules) != 1 {
		t.Fatal("release overwrote newer config", cfg, e)
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	third, e := r.AdmitCapturedRun(ctx, "started", a, nil, "proactive", "proactive", true, ptr("g"))
	if e != nil {
		t.Fatal(e)
	}
	if e = r.SetRunSession(ctx, third.ID, "live"); e != nil {
		t.Fatal(e)
	}
	ok, e = r.ReleaseUnstartedProactiveGoal(ctx, third.ID, a.ID, "g", *third.ProactiveStamp)
	if e != nil || ok {
		t.Fatal("started session released", ok, e)
	}
	if e = r.FinishRun(ctx, third.ID, FinishAgentRun{Status: "error"}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE personal_agent_runs SET error=NULL WHERE id=?`, third.ID); e != nil {
		t.Fatal(e)
	}
	a, e = r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = r.AdmitCapturedRun(ctx, "exhausted", a, nil, "proactive", "proactive", true, ptr("g"))
	kind(t, e, core.Conflict)
}
