package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

func TestSourceScheduledVectors(t *testing.T) {
	ctx := context.Background()
	t.Run("unstarted_scheduled_occurrence_rewinds_only_its_cursor", func(t *testing.T) {
		r := New(privateStore(t))
		s := activeSourceSwarm(t, r)
		fired := "2026-10-05T09:00:01+00:00"
		previous := "2026-10-05T08:00:00+00:00"
		raw := json.RawMessage(`{"cadence":"once","run_at":"2026-10-05T09:00:00+00:00","enabled":true,"directive":"keep"}`)
		a, e := r.CreateAgent(ctx, agentInput(s.ID, &raw))
		sourceOK(t, e)
		run, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired)
		sourceOK(t, e)
		if run == nil {
			t.Fatal("no reservation")
		}
		ok, e := r.ReleaseUnstartedScheduledOccurrence(ctx, run.ID, a.ID, fired, nil)
		sourceOK(t, e)
		sourceEq(t, ok, true)
		a, e = r.GetAgent(ctx, a.ID)
		sourceOK(t, e)
		onceAfter := *a.Schedule
		after := scheduleObject(t, a.Schedule)
		if _, ok := after["last_run"]; ok {
			t.Fatal(after)
		}
		sourceEq(t, after["directive"], "keep")
		v, e := r.GetRun(ctx, run.ID)
		sourceOK(t, e)
		sourceEq(t, v.Status, "stopped")
		n, e := r.ActiveRunCount(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(0))
		raw = json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"keep","last_run":"` + previous + `"}`)
		b, e := r.CreateAgent(ctx, agentInput(s.ID, &raw))
		sourceOK(t, e)
		run, e = r.ReserveScheduledRun(ctx, scheduledInput(s.ID, b.ID), *b.Schedule, fired)
		sourceOK(t, e)
		if run == nil {
			t.Fatal("no interval reservation")
		}
		ok, e = r.ReleaseUnstartedScheduledOccurrence(ctx, run.ID, b.ID, fired, &previous)
		sourceOK(t, e)
		sourceEq(t, ok, true)
		b, e = r.GetAgent(ctx, b.ID)
		sourceOK(t, e)
		intervalAfter := *b.Schedule
		after = scheduleObject(t, b.Schedule)
		sourceEq(t, after["last_run"], previous)
		sourceEq(t, after["directive"], "keep")
		started, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, b.ID), intervalAfter, fired)
		sourceOK(t, e)
		if started == nil {
			t.Fatal("no started reservation")
		}
		_, e = r.UpdateRun(ctx, started.ID, RunPatch{SessionID: ptr(ptr("sess"))})
		sourceOK(t, e)
		ok, e = r.ReleaseUnstartedScheduledOccurrence(ctx, started.ID, b.ID, fired, &previous)
		sourceOK(t, e)
		sourceEq(t, ok, false)
		b, e = r.GetAgent(ctx, b.ID)
		sourceOK(t, e)
		sourceEq(t, scheduleObject(t, b.Schedule)["last_run"], fired)
		v, e = r.GetRun(ctx, started.ID)
		sourceOK(t, e)
		sourceEq(t, v.Status, "queued")
		running, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), onceAfter, fired)
		sourceOK(t, e)
		if running == nil {
			t.Fatal("no running reservation")
		}
		_, e = r.UpdateRun(ctx, running.ID, RunPatch{Status: ptr("running")})
		sourceOK(t, e)
		ok, e = r.ReleaseUnstartedScheduledOccurrence(ctx, running.ID, a.ID, fired, nil)
		sourceOK(t, e)
		sourceEq(t, ok, false)
		a, e = r.GetAgent(ctx, a.ID)
		sourceOK(t, e)
		sourceEq(t, scheduleObject(t, a.Schedule)["last_run"], fired)
		raw = json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"old"}`)
		m, e := r.CreateAgent(ctx, agentInput(s.ID, &raw))
		sourceOK(t, e)
		moved, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, m.ID), *m.Schedule, fired)
		sourceOK(t, e)
		if moved == nil {
			t.Fatal("no moved reservation")
		}
		_, e = r.exec(ctx, "fixture", "UPDATE swarm_agents SET schedule_json=json_set(json_set(schedule_json,'$.last_run',?),'$.directive',?) WHERE id=?", "2099-01-01T00:00:00+00:00", "newer", m.ID)
		sourceOK(t, e)
		ok, e = r.ReleaseUnstartedScheduledOccurrence(ctx, moved.ID, m.ID, fired, nil)
		sourceOK(t, e)
		sourceEq(t, ok, true)
		m, e = r.GetAgent(ctx, m.ID)
		sourceOK(t, e)
		after = scheduleObject(t, m.Schedule)
		sourceEq(t, after["last_run"], "2099-01-01T00:00:00+00:00")
		sourceEq(t, after["directive"], "newer")
		v, e = r.GetRun(ctx, moved.ID)
		sourceOK(t, e)
		sourceEq(t, v.Status, "stopped")
	})
	t.Run("agent_edit_carries_schedule_cursor", func(t *testing.T) {
		r := New(privateStore(t))
		s := activeSourceSwarm(t, r)
		raw := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"a"}`)
		a, e := r.CreateAgent(ctx, agentInput(s.ID, &raw))
		sourceOK(t, e)
		seen := scheduleObject(t, a.Schedule)
		fired := "2026-10-05T09:00:00+00:00"
		run, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), *a.Schedule, fired)
		sourceOK(t, e)
		if run == nil {
			t.Fatal("no run")
		}
		a, e = r.GetAgent(ctx, a.ID)
		sourceOK(t, e)
		sourceEq(t, scheduleObject(t, a.Schedule)["last_run"], fired)
		edited := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"b","last_run":null}`)
		a, e = r.UpdateAgent(ctx, a.ID, AgentPatch{Schedule: ptr(&edited)})
		sourceOK(t, e)
		s2 := scheduleObject(t, a.Schedule)
		sourceEq(t, s2["last_run"], fired)
		sourceEq(t, s2["armed_at"], seen["armed_at"])
		sourceEq(t, s2["directive"], "b")
		recadence := json.RawMessage(`{"cadence":"interval","every_min":30,"enabled":true,"directive":"b"}`)
		a, e = r.UpdateAgent(ctx, a.ID, AgentPatch{Schedule: ptr(&recadence)})
		sourceOK(t, e)
		s3 := scheduleObject(t, a.Schedule)
		sourceEq(t, s3["last_run"], fired)
		if s3["armed_at"] == seen["armed_at"] {
			t.Fatal("cadence did not rearm")
		}
	})
	t.Run("scheduled_reservation_never_reverts_a_concurrent_edit", func(t *testing.T) {
		r := New(privateStore(t))
		s := activeSourceSwarm(t, r)
		raw := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"a"}`)
		a, e := r.CreateAgent(ctx, agentInput(s.ID, &raw))
		sourceOK(t, e)
		seen := *a.Schedule
		edited := json.RawMessage(`{"cadence":"interval","every_min":60,"enabled":true,"directive":"new"}`)
		_, e = r.UpdateAgent(ctx, a.ID, AgentPatch{Schedule: ptr(&edited)})
		sourceOK(t, e)
		run, e := r.ReserveScheduledRun(ctx, scheduledInput(s.ID, a.ID), seen, "2026-10-05T09:00:00+00:00")
		sourceOK(t, e)
		if run != nil {
			t.Fatal("stale tick admitted")
		}
		a, e = r.GetAgent(ctx, a.ID)
		sourceOK(t, e)
		after := scheduleObject(t, a.Schedule)
		sourceEq(t, after["directive"], "new")
		if _, ok := after["last_run"]; ok {
			t.Fatal(after)
		}
		n, e := r.ActiveRunCount(ctx, s.ID)
		sourceOK(t, e)
		sourceEq(t, n, int64(0))
	})
}
