package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/chronotime"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"sync/atomic"
	"testing"
	"time"
)

func dueSchedule(t *testing.T, w routeWorld) swarmrepo.SwarmAgent {
	t.Helper()
	raw := json.RawMessage(`{"enabled":true,"cadence":"once","run_at":"2020-01-01T00:00:00Z","directive":"private schedule"}`)
	agent, e := w.h.options.Repository.UpdateAgent(context.Background(), w.dev.ID, swarmrepo.AgentPatch{Schedule: nullablePointer(&raw)})
	if e != nil {
		t.Fatal(e)
	}
	if agent.Schedule == nil || !swarm.ScheduleDue(*agent.Schedule, &agent.CreatedAt, chronotime.Now()) {
		t.Fatal("source fixture is not due", agent)
	}
	return agent
}
func TestActualSchedulerStoppedAndVerifyingNeverReserveDueAgent(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	agent := dueSchedule(t, w)
	var stop atomic.Bool
	stop.Store(true)
	if e := w.h.SchedulerScan(ctx, &stop); e != nil {
		t.Fatal(e)
	}
	stop.Store(false)
	guard, ok := w.h.options.Control.AdmitVerification(w.task.ID, agent.ID, w.task.SwarmID)
	if !ok {
		t.Fatal("verification")
	}
	defer guard.Close()
	if e := w.h.SchedulerScan(ctx, &stop); e != nil {
		t.Fatal(e)
	}
	runs, e := w.h.options.Repository.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &w.task.SwarmID})
	if e != nil || len(runs) != 0 {
		t.Fatal("verifying branch reserved", runs, e)
	}
	current, e := w.h.options.Repository.GetAgent(ctx, agent.ID)
	if e != nil || current.Schedule == nil {
		t.Fatal(current, e)
	}
	if selectedString(*current.Schedule, "last_run") != nil {
		t.Fatal("unstarted occurrence consumed", string(*current.Schedule))
	}
}
func TestActualSchedulerStopWhileLifecycleGateHeldCannotAdvanceCursor(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	agent := dueSchedule(t, w)
	unlock, e := w.h.options.Control.Operation(ctx, w.task.SwarmID)
	if e != nil {
		t.Fatal(e)
	}
	var stop atomic.Bool
	done := make(chan error, 1)
	go func() { done <- w.h.SchedulerScan(ctx, &stop) }()
	select {
	case e := <-done:
		unlock()
		t.Fatal("scan crossed held source lifecycle gate", e)
	case <-time.After(20 * time.Millisecond):
	}
	stop.Store(true)
	unlock()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	current, e := w.h.options.Repository.GetAgent(ctx, agent.ID)
	if e != nil || current.Schedule == nil || selectedString(*current.Schedule, "last_run") != nil {
		t.Fatal(current, e)
	}
	runs, e := w.h.options.Repository.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &w.task.SwarmID})
	if e != nil || len(runs) != 0 {
		t.Fatal("stop launched or reserved after await", runs, e)
	}
}
func TestActualUtilizationOnlyAnnouncesSavedRebalanceAndRespectsVerification(t *testing.T) {
	for _, reject := range []bool{false, true} {
		name := "saved"
		if reject {
			name = "failed write"
		}
		t.Run(name, func(t *testing.T) {
			w := routingWorld(t)
			ctx := context.Background()
			repo := w.h.options.Repository
			if _, e := repo.UpdateTask(ctx, w.task.ID, swarmrepo.TaskPatch{Status: valuePointer("todo")}); e != nil {
				t.Fatal(e)
			}
			w.run(t, "task")
			if reject {
				if _, e := w.h.options.Store.Writer.Exec(`CREATE TRIGGER reject_private_reassignment BEFORE UPDATE OF assignee_agent_id ON swarm_tasks BEGIN SELECT RAISE(FAIL,'private rejected move'); END`); e != nil {
					t.Fatal(e)
				}
			}
			if e := w.h.checkUtilization(ctx, w.task.SwarmID, new(atomic.Bool)); e != nil {
				t.Fatal(e)
			}
			current := w.current(t)
			want := w.manager.ID
			if reject {
				want = w.dev.ID
			}
			if current.AssigneeAgentID == nil || *current.AssigneeAgentID != want {
				t.Fatal(current)
			}
			posts := w.posts(t, "status")
			if reject && len(posts) != 0 {
				t.Fatal("unsaved assignment announced", posts)
			}
			all, e := repo.ListBoard(ctx, w.task.SwarmID, nil, nil, 100)
			if e != nil {
				t.Fatal(e)
			}
			if !reject && (len(all) != 1 || all[0].Kind != "status") {
				t.Fatal(all)
			}
			runs, e := repo.ListRuns(ctx, swarmrepo.RunFilter{SwarmID: &w.task.SwarmID})
			if e != nil || len(runs) != 1 {
				t.Fatal("structural rebalance bought an agent turn", runs, e)
			}
		})
	}
}
func TestOwnedSchedulerSupervisorStopAndCloseFence(t *testing.T) {
	w := routingWorld(t)
	scheduler, e := w.h.StartScheduler()
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = scheduler.CloseContext(ctx); e != nil {
		t.Fatal(e)
	}
	if e = w.h.CloseContext(ctx); e != nil {
		t.Fatal(e)
	}
	if late, e := w.h.StartScheduler(); e == nil || late != nil {
		t.Fatal("closed host scheduler admitted", late, e)
	}
}

func TestOwnedSchedulerReleaseJoinsCursorCleanupAfterHostContextCancellation(t *testing.T) {
	w := routingWorld(t)
	ctx := context.Background()
	agent := dueSchedule(t, w)
	fired := chronotime.Now().RFC3339()
	run, e := w.h.options.Repository.ReserveScheduledRun(ctx, swarmrepo.NewRun{WorkspaceID: w.task.WorkspaceID, SwarmID: w.task.SwarmID, AgentID: agent.ID, Kind: "scheduled", Trigger: "scheduled"}, *agent.Schedule, fired)
	if e != nil || run == nil {
		t.Fatal(run, e)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	w.h.releaseUnstartedScheduled(cancelled, run.ID, agent.ID, fired, nil)
	row, e := w.h.options.Repository.GetRun(ctx, run.ID)
	if e != nil || row.Status != "stopped" || row.Error == nil || *row.Error != swarmrepo.UnstartedScheduledStop || row.SessionID != nil {
		t.Fatal("unstarted owned work/cursor abandoned on cancellation", row, e)
	}
	current, e := w.h.options.Repository.GetAgent(ctx, agent.ID)
	if e != nil || current.Schedule == nil || selectedString(*current.Schedule, "last_run") != nil {
		t.Fatal("one-shot cursor consumed without a child", current, e)
	}
}
