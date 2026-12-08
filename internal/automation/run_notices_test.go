package automation

import (
	"context"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

func noticeFixture(t *testing.T) (*RunNotices, *notifications.Repo, *events.Bus, *ScheduledTasksRepo) {
	t.Helper()
	tasks, store := scheduledFixture(t)
	bus, e := events.NewBus(128)
	must(t, e)
	t.Cleanup(bus.Close)
	repo, e := notifications.New(store)
	must(t, e)
	service, e := notifications.NewService(repo, bus)
	must(t, e)
	notices, e := NewRunNotices(context.Background(), RunNoticeOptions{Store: store, Notifications: service, Events: bus})
	must(t, e)
	t.Cleanup(notices.Close)
	return notices, repo, bus, tasks
}
func TestRunNoticesSourceStreakPerEntityClearAndClip(t *testing.T) {
	n, repo, _, _ := noticeFixture(t)
	ctx := context.Background()
	entry := RunNotice{Key: StreakKey("scheduled_task", "task"), Severity: events.NoticeSeverityError, Title: "Failed", Body: "a\n b\tc", Route: "scheduled-tasks/task/runs/run", WorkspaceID: pointer("ws")}
	for i := 0; i < 3; i++ {
		must(t, n.NotifyFailure(ctx, entry))
	}
	list, e := repo.List(ctx, 100, notifications.Access{})
	must(t, e)
	if len(list) != 1 || list[0].Body != "a b c" || list[0].SourceKey == nil || *list[0].SourceKey != entry.Key || list[0].Action == nil || list[0].Action.Route != entry.Route {
		t.Fatal(list)
	}
	n.Clear(entry.Key)
	entry.Body = strings.Repeat("世", 301)
	must(t, n.NotifyFailure(ctx, entry))
	list, e = repo.List(ctx, 100, notifications.Access{})
	must(t, e)
	if len(list) != 1 || len([]rune(list[0].Body)) != 301 || !strings.HasSuffix(list[0].Body, "…") {
		t.Fatal(list)
	}
	other := entry
	other.Key = StreakKey("workflow", "other")
	must(t, n.NotifyFailure(ctx, other))
	list, e = repo.List(ctx, 100, notifications.Access{})
	must(t, e)
	if len(list) != 2 {
		t.Fatal(list)
	}
	if clipNotice("a\n b\tc", 10) != "a b c" || clipNotice("abcdef", 3) != "abc…" {
		t.Fatal("clip")
	}
	n.Close()
	if n.Post(ctx, entry) == nil {
		t.Fatal("closed helper admitted write")
	}
}
func TestRunNoticesSourceVerdictsAndApprovalGateCleanup(t *testing.T) {
	if runVerdict("error", false) != verdictFailed || runVerdict("success", false) != verdictSucceeded || runVerdict("running", true) != verdictNeedsApproval || runVerdict("running", false) != verdictNothing || runVerdict("canceled", false) != verdictNothing {
		t.Fatal("workflow verdicts")
	}
	for _, status := range []string{"exhausted", "blocked", "failed", "succeeded"} {
		if _, _, ok := loopNotice(status); !ok {
			t.Fatal(status)
		}
	}
	for _, status := range []string{"running", "paused", "stopped"} {
		if _, _, ok := loopNotice(status); ok {
			t.Fatal(status)
		}
	}
	n, _, _, _ := noticeFixture(t)
	a, b, other := approvalGatePrefix("run")+"n1", approvalGatePrefix("run")+"n2", approvalGatePrefix("other")+"n1"
	if !n.beginStreak(a) || !n.beginStreak(b) || !n.beginStreak(other) {
		t.Fatal("initial claims")
	}
	n.clearApprovalGates("run")
	if !n.beginStreak(a) || !n.beginStreak(b) || n.beginStreak(other) {
		t.Fatal("incorrect gate cleanup")
	}
}
func TestRunNoticesActualWorkflowAndGoalEventsPersistAndCloseJoins(t *testing.T) {
	n, repo, bus, tasks := noticeFixture(t)
	ctx := context.Background()
	_, e := tasks.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES('owner','private','none','2026-01-01T00:00:00Z')`)
	must(t, e)
	wfRepo := workflows.NewStore(tasks.store)
	wf, e := wfRepo.Create(ctx, "ws", "Private workflow", "", "", workflows.Graph{}, "owner")
	must(t, e)
	run, e := wfRepo.CreateRun(ctx, wf.ID, "ws", nil, nil)
	must(t, e)
	must(t, n.StartListener(ctx))
	node := "gate"
	_, e = bus.Publish(events.WorkflowRunUpdated{RunID: run.ID, Status: "running", NodeID: &node, WaitingApproval: true})
	must(t, e)
	until := time.Now().Add(time.Second)
	for {
		rows, e := repo.List(ctx, 100, notifications.Access{})
		must(t, e)
		if len(rows) == 1 {
			if rows[0].Severity != events.NoticeSeverityWarn || !strings.Contains(rows[0].Title, "waiting for your approval") {
				t.Fatal(rows)
			}
			break
		}
		if time.Now().After(until) {
			t.Fatal("listener did not persist approval")
		}
		time.Sleep(time.Millisecond)
	}
	goal, e := NewGoalLoopsRepo(tasks.store).Create(ctx, NewGoalLoop{WorkspaceID: "ws", CreatedBy: "owner", Name: "Private goal", Definition: GoalLoopDefinition{Title: "goal", AcceptanceCriteria: []AcceptanceCriterion{}}, Limits: DefaultGoalLoopLimits(), Config: DefaultGoalLoopConfig()})
	must(t, e)
	_, e = bus.Publish(events.GoalLoopUpdated{LoopID: goal.ID, Status: "blocked"})
	must(t, e)
	until = time.Now().Add(time.Second)
	for {
		rows, e := repo.List(ctx, 100, notifications.Access{})
		must(t, e)
		if len(rows) == 2 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("goal event missing")
		}
		time.Sleep(time.Millisecond)
	}
	n.Close()
	must(t, tasks.store.Reader.Ping())
	if e = n.StartListener(ctx); e == nil {
		t.Fatal("closed listener restarted")
	}
}
