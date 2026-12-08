package state

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// Source's file_pool is an empty WAL pool, not a migrated application DB:
// application indexes let optimize allocate sqlite_stat1 pages, changing its
// literal freelist predicate. Keep the original case's real SQLite setup.
func maintenanceSourcePool(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "maintenance.db")
	writer, e := sql.Open("otto_state_sqlite3", dsn(path, false))
	if e != nil {
		t.Fatal(e)
	}
	if e = writer.Ping(); e != nil {
		writer.Close()
		t.Fatal(e)
	}
	reader, e := sql.Open("otto_state_sqlite3", dsn(path, true))
	if e != nil {
		writer.Close()
		t.Fatal(e)
	}
	s := &Store{Writer: writer, Reader: reader}
	t.Cleanup(func() { s.Close() })
	return s
}
func maintenanceFragment(t *testing.T, s *Store, n int, keep int) {
	t.Helper()
	if _, e := s.Writer.Exec(`CREATE TABLE maintenance_private(id INTEGER PRIMARY KEY,k TEXT,b BLOB);CREATE INDEX maintenance_private_k ON maintenance_private(k)`); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < n; i++ {
		if _, e := s.Writer.Exec(`INSERT INTO maintenance_private(k,b)VALUES(?,zeroblob(8192))`, i%7); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.Writer.Exec(`DELETE FROM maintenance_private WHERE id>?`, keep); e != nil {
		t.Fatal(e)
	}
}

// Literal original maintenance.rs compact_converts_to_incremental_and_frees_pages.
func TestMaintenanceSourceCompactConvertsAndHourlyReclaims(t *testing.T) {
	s := maintenanceSourcePool(t)
	ctx := context.Background()
	maintenanceFragment(t, s, 200, 0)
	if _, e := s.Writer.Exec(`DROP INDEX maintenance_private_k`); e != nil {
		t.Fatal(e)
	}
	before, e := MaintenanceStats(ctx, s)
	if e != nil {
		t.Fatal(e)
	}
	if before.AutoVacuum != 0 || before.FreelistCount <= 100 {
		t.Fatal(before)
	}
	h, e := MaintenanceHourly(ctx, s)
	if e != nil || h.VacuumedPages != 0 {
		t.Fatal(h, e)
	}
	after, e := MaintenanceStats(ctx, s)
	if e != nil || after.FreelistCount != before.FreelistCount {
		t.Fatal(after, e)
	}
	compact, e := MaintenanceCompact(ctx, s)
	if e != nil || compact.AutoVacuum != 2 || compact.FreedBytes <= 0 {
		t.Fatal(compact, e)
	}
	after, e = MaintenanceStats(ctx, s)
	if e != nil || after.FreelistCount != 0 {
		t.Fatal(after, e)
	}
	for i := 0; i < 50; i++ {
		if _, e = s.Writer.Exec(`INSERT INTO maintenance_private(k,b)VALUES('private',zeroblob(8192))`); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = s.Writer.Exec(`DELETE FROM maintenance_private`); e != nil {
		t.Fatal(e)
	}
	after, e = MaintenanceStats(ctx, s)
	if e != nil || after.FreelistCount <= 0 {
		t.Fatal(after, e)
	}
	h, e = MaintenanceHourly(ctx, s)
	if e != nil || h.VacuumedPages <= 0 {
		t.Fatal(h, e)
	}
	after, e = MaintenanceStats(ctx, s)
	if e != nil || after.FreelistCount != 0 {
		t.Fatal(after, e)
	}
}
func TestMaintenanceSourceCompactionTriggerAndStrictThresholds(t *testing.T) {
	for _, tc := range []struct {
		pages, free, mode int64
		want              bool
	}{{223437, 79559, 0, true}, {223437, 79559, 2, false}, {10000, 3000, 0, false}, {250000, 25000, 0, false}, {0, 0, 0, false}, {80000, 16384, 0, false}, {81920, 16384, 0, false}, {81920, 16385, 0, true}} {
		s := DBStats{PageSize: 4096, PageCount: tc.pages, FreelistCount: tc.free, AutoVacuum: tc.mode}
		if got := NeedsCompaction(s); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestMaintenanceSourceBootPlannerAndOneTimeSmallCompaction(t *testing.T) {
	s := maintenanceSourcePool(t)
	ctx := context.Background()
	maintenanceFragment(t, s, 200, 20)
	b, e := MaintenanceBoot(ctx, s)
	if e != nil || b.Compacted != nil || b.DeferredCompaction {
		t.Fatal(b, e)
	}
	if n := scalar(t, s.Reader, `SELECT COUNT(*) FROM sqlite_master WHERE name='sqlite_stat1'`); n != 1 {
		t.Fatal(n)
	}
	b, e = maintenanceBootWith(ctx, s, 0)
	if e != nil || b.Compacted == nil || b.Compacted.AutoVacuum != 2 || b.Compacted.FreedBytes <= 0 {
		t.Fatal(b, e)
	}
	b, e = maintenanceBootWith(ctx, s, 0)
	if e != nil || b.Compacted != nil || b.DeferredCompaction {
		t.Fatal(b, e)
	}
}
func TestMaintenanceCheckpointBusyFallbackAndTimeoutRestored(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	s.Writer.SetMaxOpenConns(1)
	if _, e := s.Writer.Exec(`CREATE TABLE maintenance_checkpoint(v);INSERT INTO maintenance_checkpoint VALUES(1)`); e != nil {
		t.Fatal(e)
	}
	tx, e := s.Reader.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	var n int
	if e = tx.QueryRow(`SELECT v FROM maintenance_checkpoint`).Scan(&n); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`INSERT INTO maintenance_checkpoint VALUES(2)`); e != nil {
		t.Fatal(e)
	}
	started := time.Now()
	h, e := MaintenanceHourly(ctx, s)
	if e != nil || !h.CheckpointFellBack {
		t.Fatal(h, e)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatal("source short checkpoint wait lost")
	}
	if n := scalar(t, s.Writer, `PRAGMA busy_timeout`); n != 5000 {
		t.Fatal("timeout not restored", n)
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	_, e = MaintenanceHourly(c, s)
	if !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("cancellation lost", e)
	}
	if n := scalar(t, s.Writer, `PRAGMA busy_timeout`); n != 5000 {
		t.Fatal("canceled checkpoint leaked timeout", n)
	}
}
