package state

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func offlineSeed(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "otto.db")
	db, e := sql.Open("sqlite3", p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, q := range []string{"PRAGMA journal_mode=WAL", `CREATE TABLE blobs (id INTEGER PRIMARY KEY, data BLOB)`, `CREATE INDEX blobs_id ON blobs(id)`} {
		if _, e = db.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 200; i++ {
		if _, e = tx.Exec("INSERT INTO blobs(data) VALUES(zeroblob(8192))"); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("DELETE FROM blobs WHERE id>20"); e != nil {
		t.Fatal(e)
	}
	return p
}
func offlineRows(t *testing.T, p string) (int, int) {
	t.Helper()
	d, e := sql.Open("sqlite3", p)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	var n, a int
	if e = d.QueryRow("SELECT count(*) FROM blobs").Scan(&n); e != nil {
		t.Fatal(e)
	}
	if e = d.QueryRow("PRAGMA auto_vacuum").Scan(&a); e != nil {
		t.Fatal(e)
	}
	return n, a
}
func TestOfflineCompactionSourceLifecycle(t *testing.T) {
	ctx := context.Background()
	p := offlineSeed(t)
	before, _ := os.Stat(p)
	if o := OfflineCompactAtBoot(ctx, p); o.Kind != OfflineNotNeeded {
		t.Fatalf("tiny default: %+v", o)
	}
	o := offlineCompactWith(ctx, p, 0, nil)
	if o.Kind != OfflineCompacted || o.Report == nil {
		t.Fatalf("compact: %+v", o)
	}
	if o.Report.AutoVacuum != 2 || o.Report.FreedBytes <= 0 || o.Report.AfterBytes >= o.Report.BeforeBytes {
		t.Fatalf("report: %+v", o.Report)
	}
	after, _ := os.Stat(p)
	if after.Size() >= before.Size() {
		t.Fatal("file did not shrink")
	}
	if n, a := offlineRows(t, p); n != 20 || a != 2 {
		t.Fatalf("copy: %d %d", n, a)
	}
	if !offlineExists(p+offlinePreSuffix) || offlineExists(p+offlineTmpSuffix) {
		t.Fatal("swap artifacts")
	}
	d, e := sql.Open("sqlite3", p)
	if e != nil {
		t.Fatal(e)
	}
	start := time.Now()
	_, e = d.Exec("INSERT INTO blobs(data) VALUES(zeroblob(10))")
	d.Close()
	if e != nil || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("new db write: %v", e)
	}
	if !ConfirmOfflineCompaction(p) || ConfirmOfflineCompaction(p) || offlineExists(p+offlinePreSuffix) {
		t.Fatal("confirmation")
	}
	if o = offlineCompactWith(ctx, p, 0, nil); o.Kind != OfflineNotNeeded {
		t.Fatalf("converted: %+v", o)
	}
}
func TestOfflineCompactionSourceRollbackRequestCancel(t *testing.T) {
	ctx := context.Background()
	p := offlineSeed(t)
	o := offlineCompactWith(ctx, p, 0, nil)
	if o.Kind != OfflineCompacted {
		t.Fatal(o)
	}
	if e := os.WriteFile(p+"-wal", []byte("invalid new WAL"), 0600); e != nil {
		t.Fatal(e)
	}
	if o = offlineCompactWith(ctx, p, 0, nil); o.Kind != OfflineRolledBack {
		t.Fatal(o)
	}
	if offlineExists(p+"-wal") || offlineExists(p+offlinePreSuffix) {
		t.Fatal("rollback artifacts")
	}
	if n, a := offlineRows(t, p); n != 20 || a != 0 {
		t.Fatalf("original: %d %d", n, a)
	}
	if o = offlineCompactWith(ctx, p, 0, nil); o.Kind != OfflineNotNeeded {
		t.Fatal(o)
	}
	if e := RequestCompaction(p); e != nil {
		t.Fatal(e)
	}
	if !CompactionScheduled(p, DBStats{}) {
		t.Fatal("request missing")
	}
	if o = OfflineCompactAtBoot(ctx, p); o.Kind != OfflineCompacted {
		t.Fatal(o)
	}
	if offlineExists(p + offlineRequestSuffix) {
		t.Fatal("consumed request retained")
	}
	if !ConfirmOfflineCompaction(p) {
		t.Fatal("confirm")
	}
	if n, a := offlineRows(t, p); n != 20 || a != 2 {
		t.Fatalf("forced: %d %d", n, a)
	}
	if e := RequestCompaction(p); e != nil {
		t.Fatal(e)
	}
	if !CancelCompactionRequest(p) || CompactionScheduled(p, DBStats{}) || CancelCompactionRequest(p) {
		t.Fatal("cancel semantics")
	}
}
func TestOfflineCompactionEstimateAndBoundaries(t *testing.T) {
	s := DBStats{PageSize: 4096, PageCount: 223437, FreelistCount: 78607}
	v := EstimateOfflineCompactMS(s)
	if v < 2000 || v >= 10000 {
		t.Fatal(v)
	}
	if EstimateOfflineCompactMS(DBStats{PageSize: 4096, PageCount: 10}) != 500 {
		t.Fatal("floor")
	}
	p := filepath.Join(t.TempDir(), "otto.db")
	s = DBStats{PageSize: 1, PageCount: BootOfflineCompactMaxLiveBytes + 2*1024*1024*1024, FreelistCount: 2 * 1024 * 1024 * 1024}
	if !CompactionScheduled(p, s) {
		t.Fatal("inclusive 4GiB")
	}
	s.PageCount++
	if CompactionScheduled(p, s) {
		t.Fatal("over 4GiB")
	}
}
func TestOfflineCompactionValidationBarrier(t *testing.T) {
	p := offlineSeed(t)
	dir := filepath.Dir(p)
	if e := os.WriteFile(filepath.Join(dir, "OTTO_MIGRATION_VALIDATION_ONLY"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{offlineTmpSuffix, offlinePreSuffix, offlineSwapSuffix, offlineRequestSuffix} {
		if e := os.WriteFile(p+s, []byte("untouched"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if o := OfflineCompactAtBoot(context.Background(), p); o.Kind != OfflineSkipped {
		t.Fatal(o)
	}
	if e := RequestCompaction(p); e == nil {
		t.Fatal("request mutated validation profile")
	}
	if CancelCompactionRequest(p) || ConfirmOfflineCompaction(p) {
		t.Fatal("marker mutation")
	}
	for _, s := range []string{offlineTmpSuffix, offlinePreSuffix, offlineSwapSuffix, offlineRequestSuffix} {
		b, e := os.ReadFile(p + s)
		if e != nil || string(b) != "untouched" {
			t.Fatalf("barrier mutated %s", s)
		}
	}
}

func TestOfflineCompactionPrivateCrashBoundaries(t *testing.T) {
	for _, phase := range []string{"marked", "original_moved", "swapped"} {
		t.Run(phase, func(t *testing.T) {
			p := offlineSeed(t)
			o := offlineCompactWith(context.Background(), p, 0, func(s string) error {
				if s == phase {
					return errors.New("simulated power loss")
				}
				return nil
			})
			if o.Kind != OfflineSkipped || !offlineExists(p+offlineSwapSuffix) {
				t.Fatalf("fault: %+v", o)
			}
			if o = OfflineCompactAtBoot(context.Background(), p); o.Kind != OfflineRolledBack {
				t.Fatal(o)
			}
			if n, a := offlineRows(t, p); n != 20 || a != 0 {
				t.Fatalf("recovery lost original: %d %d", n, a)
			}
		})
	}
}
func TestOfflineCompactionVerificationRefusesDamagedCopy(t *testing.T) {
	p := offlineSeed(t)
	o := offlineCompactWith(context.Background(), p, 0, func(phase string) error {
		if phase != "copied" {
			return nil
		}
		d, e := sql.Open("sqlite3", p+offlineTmpSuffix)
		if e != nil {
			return e
		}
		defer d.Close()
		_, e = d.Exec("DELETE FROM blobs WHERE id=1")
		return e
	})
	if o.Kind != OfflineSkipped || !strings.Contains(o.Reason, "copy does not match") {
		t.Fatalf("verification: %+v", o)
	}
	if offlineExists(p+offlineSwapSuffix) || offlineExists(p+offlineTmpSuffix) {
		t.Fatal("failed verification swapped or leaked copy")
	}
	if n, a := offlineRows(t, p); n != 20 || a != 0 {
		t.Fatalf("original changed: %d %d", n, a)
	}
	if !offlineExists(p + offlineFailedSuffix) {
		t.Fatal("failure retry guard missing")
	}
}
func TestOfflineCompactionCanceledDoesNotMutate(t *testing.T) {
	p := offlineSeed(t)
	if e := os.WriteFile(p+offlineTmpSuffix, []byte("stale"), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if o := OfflineCompactAtBoot(ctx, p); o.Kind != OfflineSkipped {
		t.Fatal(o)
	}
	b, e := os.ReadFile(p + offlineTmpSuffix)
	if e != nil || string(b) != "stale" {
		t.Fatal("canceled operation mutated files")
	}
}
