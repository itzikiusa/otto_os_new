package automation

import (
	"context"
	"otto/internal/events"
	"strings"
	"testing"
	"time"
)

// Direct source automation_ctx::handoff_tests assertion: transient SQLite
// trigger failure retries; persistent failure preserves durable truth and emits
// exactly one error Notice. Every row/trigger belongs to this disposable Store.
func TestGoalSettleSourceTransientRetryAndPersistentTruth(t *testing.T) {
	repo, loop := goalFixture(t)
	ctx := context.Background()
	bus, e := events.NewBus(32)
	must(t, e)
	defer bus.Close()
	const busy = `CREATE TRIGGER gl_busy BEFORE UPDATE OF status ON goal_loops BEGIN SELECT RAISE(ABORT, 'busy'); END`
	_, e = repo.store.Writer.Exec(busy)
	must(t, e)
	dropped := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		_, e := repo.store.Writer.Exec(`DROP TRIGGER gl_busy`)
		dropped <- e
	}()
	must(t, SettleGoalStatus(ctx, repo, bus, loop.ID, GoalSucceeded, pointer("done"), nil))
	must(t, <-dropped)
	row, e := repo.Get(ctx, loop.ID)
	must(t, e)
	if row.Status != GoalSucceeded {
		t.Fatal(row)
	}
	_, e = repo.store.Writer.Exec(busy)
	must(t, e)
	subscription := bus.Subscribe()
	defer subscription.Close()
	if e = SettleGoalStatus(ctx, repo, bus, loop.ID, GoalFailed, nil, pointer("boom")); e == nil {
		t.Fatal("persistent SQLite failure hidden")
	}
	count := 0
	for {
		event, e := subscription.TryRecv()
		if e != nil {
			break
		}
		if notice, ok := event.(events.Notice); ok && notice.Level == "error" && strings.Contains(notice.Title, "goal loop") {
			count++
		}
	}
	row, e = repo.Get(ctx, loop.ID)
	must(t, e)
	if count != 1 || row.Status != GoalSucceeded {
		t.Fatal("durable status/event diverged", count, row)
	}
}
