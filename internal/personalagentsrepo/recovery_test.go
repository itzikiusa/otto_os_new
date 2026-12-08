package personalagentsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"reflect"
	"sync"
	"testing"
)

func TestSourceRecoveryStaleScansAndRetimeMatrix(t *testing.T) {
	for _, change := range []string{"agent-pause", "agent-aba", "schedule-pause", "schedule-aba", "retime-once", "retime-interval"} {
		t.Run(change, func(t *testing.T) {
			_, r := privateRepo(t)
			ctx := context.Background()
			a := newTestAgent(t, r)
			s, e := r.CreateSchedule(ctx, NewAgentSchedule{AgentID: a.ID, Schedule: []byte(`{"cadence":"once","at":"2026-10-08T09:00:00Z"}`), Timezone: "UTC", Enabled: true})
			if e != nil {
				t.Fatal(e)
			}
			switch change {
			case "agent-pause", "agent-aba":
				if _, e = r.Update(ctx, a.ID, PersonalAgentPatch{Enabled: ptr(false)}); e != nil {
					t.Fatal(e)
				}
				if change == "agent-aba" {
					if _, e = r.Update(ctx, a.ID, PersonalAgentPatch{Enabled: ptr(true)}); e != nil {
						t.Fatal(e)
					}
				}
			case "schedule-pause", "schedule-aba":
				if _, e = r.UpdateSchedule(ctx, s.ID, AgentSchedulePatch{Enabled: ptr(false)}); e != nil {
					t.Fatal(e)
				}
				if change == "schedule-aba" {
					if _, e = r.UpdateSchedule(ctx, s.ID, AgentSchedulePatch{Enabled: ptr(true)}); e != nil {
						t.Fatal(e)
					}
				}
			default:
				replacement := json.RawMessage(`{"cadence":"once","at":"2026-10-09T09:00:00Z"}`)
				if change == "retime-interval" {
					replacement = []byte(`{"cadence":"interval","every_min":60}`)
				}
				if _, e = r.UpdateSchedule(ctx, s.ID, AgentSchedulePatch{Schedule: &replacement}); e != nil {
					t.Fatal(e)
				}
				if e = r.RearmSchedule(ctx, s.ID, "2026-10-08T10:00:00Z", true); e != nil {
					t.Fatal(e)
				}
				ok, e := r.SettleCapturedSchedule(ctx, s, "2026-10-08T11:00:00Z", nil)
				if e != nil || ok {
					t.Fatal(ok, e)
				}
				now, e := r.GetSchedule(ctx, s.ID)
				if e != nil || !equalJSON(now.Schedule, replacement) || !now.Enabled || now.LastRunAt != nil {
					t.Fatal(now, e)
				}
			}
			_, e = r.AdmitCapturedRun(ctx, core.NewID(), a, &s, "schedule", "directed", false, nil)
			kind(t, e, core.Conflict)
			runs, e := r.ListRuns(ctx, a.ID, 10)
			if e != nil || len(runs) != 0 {
				t.Fatal(runs, e)
			}
			now, e := r.GetSchedule(ctx, s.ID)
			if e != nil || now.LastRunAt != nil {
				t.Fatal(now, e)
			}
		})
	}
}
func TestSourceConcurrentScheduleRetryAndAdmission(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	in := NewAgentSchedule{AgentID: a.ID, Schedule: []byte(`{"cadence":"once"}`), Enabled: true}
	var wg sync.WaitGroup
	ids := make(chan string, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, e := r.CreateScheduleOnce(ctx, in, ptr("template"), "read_only")
			ids <- s.ID
			errs <- e
		}()
	}
	wg.Wait()
	first := <-ids
	if second := <-ids; first != second {
		t.Fatal(first, second)
	}
	for i := 0; i < 2; i++ {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
	s, e := r.GetSchedule(ctx, first)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.AdmitCapturedRun(ctx, core.NewID(), a, &s, "schedule", "directed", false, nil)
			errs <- e
		}()
	}
	wg.Wait()
	ok, denied := 0, 0
	for i := 0; i < 2; i++ {
		if e := <-errs; e == nil {
			ok++
		} else {
			kind(t, e, core.Conflict)
			denied++
		}
	}
	if ok != 1 || denied != 1 {
		t.Fatal(ok, denied)
	}
	n, e := r.ReapRunning(ctx)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	now, e := r.GetSchedule(ctx, s.ID)
	if e != nil || !now.Enabled || now.LastRunAt != nil {
		t.Fatal("reap maynot fireonce", now, e)
	}
	_, e = r.AdmitCapturedRun(ctx, core.NewID(), a, &s, "schedule", "directed", false, nil)
	kind(t, e, core.Conflict)
	settled, e := r.SettleCapturedSchedule(ctx, s, "done", nil)
	if e != nil || !settled {
		t.Fatal(settled, e)
	}
	now, e = r.GetSchedule(ctx, s.ID)
	if e != nil || now.Enabled || now.LastRunAt == nil {
		t.Fatal(now, e)
	}
}
func TestSourceProactiveCaptureBeforeEditSiblingAndResetPersistence(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	cfg := DefaultAgentAutonomy()
	cfg.Proactive.Enabled = true
	cfg.Goals = []StandingGoal{{ID: "one", Text: "watch", Enabled: true, LastRunAt: ptr("old")}, {ID: "two", Text: "other", Enabled: true, LastRunAt: ptr("sibling")}}
	if e := r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	stale, e := r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	cfg.Goals[0].LastRunAt = ptr("before-admission")
	if e = r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	_, e = r.AdmitCapturedRun(ctx, "stale", stale, nil, "proactive", "proactive", true, ptr("one"))
	kind(t, e, core.Conflict)
	a, e = r.Get(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.AdmitCapturedRun(ctx, "fresh", a, nil, "proactive", "proactive", true, ptr("one"))
	if e != nil || run.ProactiveStamp == nil || *run.ProactiveStamp.Previous != "before-admission" {
		t.Fatal(run, e)
	}
	cfg, e = r.Autonomy(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	cfg.Goals[0].Text = "edited"
	if e = r.SaveAutonomy(ctx, a.ID, cfg); e != nil {
		t.Fatal(e)
	}
	ok, e := r.ReleaseUnstartedProactiveGoal(ctx, run.ID, a.ID, "one", *run.ProactiveStamp)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	got, e := r.Autonomy(ctx, a.ID)
	if e != nil || got.Goals[0].Text != "edited" || *got.Goals[0].LastRunAt != "before-admission" || *got.Goals[1].LastRunAt != "sibling" {
		t.Fatal(got, e)
	}
	run, e = r.GetRun(ctx, run.ID)
	if e != nil || run.Status != "error" || run.Error == nil || *run.Error != StoppedBeforeSession || run.FinishedAt == nil {
		t.Fatal(run, e)
	}
	cfg = got
	_, e = r.SaveContext(ctx, a.ID, "missing", "keep context")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.CreateSchedule(ctx, NewAgentSchedule{AgentID: a.ID, Schedule: []byte(`{}`)}); e != nil {
		t.Fatal(e)
	}
	if e = r.SetChatSession(ctx, a.ID, ptr("chat")); e != nil {
		t.Fatal(e)
	}
	paths, e := r.ResetAgent(ctx, a.ID)
	if e != nil || len(paths) != 0 {
		t.Fatal(paths, e)
	}
	rows, e := r.ListSchedules(ctx, a.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	got, e = r.Autonomy(ctx, a.ID)
	if e != nil || !reflect.DeepEqual(got, cfg) {
		t.Fatal("reset erasedautonomy", got, e)
	}
	text, _, e := r.Context(ctx, a.ID)
	if e != nil || text != "keep context" {
		t.Fatal(text, e)
	}
}
func TestSourceDeliveryBaselineFullMatrixAndFeedProjection(t *testing.T) {
	s, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	cases := []struct {
		delivered bool
		error     *string
		skipped   bool
		mode      string
		want      *string
	}{{false, ptr("offline"), false, "directed", nil}, {false, nil, true, "proactive", nil}, {false, nil, false, "directed", nil}, {true, nil, false, "directed", ptr("h3")}, {false, ptr("offline"), false, "directed", nil}, {false, nil, true, "proactive", nil}, {true, nil, false, "directed", ptr("h6")}, {false, nil, true, "directed", ptr("h7")}}
	for i, c := range cases {
		run, e := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: a.WorkspaceID})
		if e != nil {
			t.Fatal(e)
		}
		hash := []string{"h0", "h1", "h2", "h3", "h4", "h5", "h6", "h7"}[i]
		if e = r.FinishRun(ctx, run.ID, FinishAgentRun{Status: "ok", Delivered: c.delivered, DeliveryError: c.error, SkippedDelivery: c.skipped, ReportHash: &hash}); e != nil {
			t.Fatal(e)
		}
		if _, e = s.Writer.Exec(`UPDATE personal_agent_runs SET started_at=?,mode=? WHERE id=?`, []string{"0", "1", "2", "3", "4", "5", "6", "7"}[i], c.mode, run.ID); e != nil {
			t.Fatal(e)
		}
		actual, e := r.LastOKReportHash(ctx, a.ID, "next")
		if e != nil || !reflect.DeepEqual(actual, c.want) {
			t.Fatal(i, actual, c.want, e)
		}
	}
	feed, e := r.ListRunsForFeed(ctx, a.ID, 20)
	if e != nil {
		t.Fatal(e)
	}
	full, e := r.ListRuns(ctx, a.ID, 20)
	if e != nil {
		t.Fatal(e)
	}
	for i := range feed {
		feed[i].Summary = ""
		full[i].Summary = ""
	}
	if !reflect.DeepEqual(feed, full) {
		t.Fatal("non-summary projection differs")
	}
}
