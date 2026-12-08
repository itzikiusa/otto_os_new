package automation

import (
	"context"
	"database/sql"
	"testing"
)

// The source repository fixture helpers are test-only there and here. Runtime
// code must settle the captured generation and edit/rearm atomically.
func sourceSetRuntime(t *testing.T, r *ScheduledTasksRepo, id string, last *string, status string, next *string) {
	t.Helper()
	_, e := r.store.Writer.Exec(`UPDATE scheduled_tasks SET last_run_at=COALESCE(?,last_run_at),last_status=?,next_run_at=? WHERE id=?`, last, status, next, id)
	must(t, e)
}
func sourceRearm(t *testing.T, r *ScheduledTasksRepo, id, at string, reset bool) {
	t.Helper()
	_, e := r.store.Writer.Exec(`UPDATE scheduled_tasks SET armed_at=?,schedule_generation=schedule_generation+1,last_run_at=CASE WHEN ? THEN NULL ELSE last_run_at END WHERE id=?`, at, reset, id)
	must(t, e)
}
func TestScheduledSourceArmedCreationRearmAndManualStatus(t *testing.T) {
	r, _ := scheduledFixture(t)
	ctx := context.Background()
	v := taskFixture(t, r)
	if v.ArmedAt == nil || *v.ArmedAt != v.CreatedAt {
		t.Fatal(v)
	}
	sourceSetRuntime(t, r, v.ID, pointer("2026-09-01T10:00:00+00:00"), "ok", nil)
	sourceRearm(t, r, v.ID, "2026-09-02T00:00:00+00:00", false)
	got, e := r.Get(ctx, v.ID)
	must(t, e)
	if *got.ArmedAt != "2026-09-02T00:00:00+00:00" || got.LastRunAt == nil || *got.LastRunAt != "2026-09-01T10:00:00+00:00" {
		t.Fatal(got)
	}
	sourceRearm(t, r, v.ID, "2026-09-03T00:00:00+00:00", true)
	got, e = r.Get(ctx, v.ID)
	must(t, e)
	if got.LastRunAt != nil {
		t.Fatal(got)
	}
	must(t, r.SetLastStatus(ctx, v.ID, "error"))
	got, e = r.Get(ctx, v.ID)
	must(t, e)
	if got.LastRunAt != nil || *got.LastStatus != "error" {
		t.Fatal(got)
	}
}

type countedReader struct {
	queryer
	queries int
}

func (c *countedReader) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.queryer.QueryContext(ctx, q, args...)
}
func TestScheduledSourceTickScanIsOneQueryForAnyN(t *testing.T) {
	r, s := scheduledFixture(t)
	for i := 0; i < 8; i++ {
		taskFixture(t, r)
	}
	count := &countedReader{queryer: s.Reader}
	r.reader = count
	enabled, e := r.ListEnabled(context.Background())
	must(t, e)
	if len(enabled) != 8 || count.queries != 1 {
		t.Fatal(len(enabled), count.queries)
	}
}
