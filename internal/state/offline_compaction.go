package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"
)

const (
	offlineRequestSuffix                 = ".compact-requested"
	offlineTmpSuffix                     = ".compact-tmp"
	offlinePreSuffix                     = ".precompact"
	offlineSwapSuffix                    = ".compact-swapped"
	offlineFailedSuffix                  = ".compact-failed"
	BootOfflineCompactMaxLiveBytes int64 = 4 * 1024 * 1024 * 1024
	offlineBytesPerSecond          int64 = 150 * 1024 * 1024
)

type OfflineKind string

const (
	OfflineNotNeeded  OfflineKind = "not_needed"
	OfflineCompacted  OfflineKind = "compacted"
	OfflineRolledBack OfflineKind = "rolled_back"
	OfflineSkipped    OfflineKind = "skipped"
)

type OfflineOutcome struct {
	Kind   OfflineKind
	Report *CompactReport
	Reason string
}

// CheckCompactionProfile must precede every mutation, including stale-file cleanup.
// Preserve the supplied path's parent spelling: cleaning symlink/.. can inspect a
// different profile than the kernel will open.
func CheckCompactionProfile(db string) error {
	i := strings.LastIndexByte(db, '/')
	leaf := db[i+1:]
	if leaf == "" || leaf == "." || leaf == ".." {
		return errors.New("offline compact: explicit database file path is required")
	}
	dir := "."
	if i >= 0 {
		dir = db[:i]
		if dir == "" {
			dir = "/"
		}
	}
	_, e := os.Lstat(dir + "/OTTO_MIGRATION_VALIDATION_ONLY")
	if e == nil {
		return errors.New("profile is validation-only; explicit adoption is required before daemon startup")
	}
	if !errors.Is(e, os.ErrNotExist) {
		return errors.New("cannot verify profile adoption state; daemon startup refused")
	}
	return nil
}
func offlineExists(p string) bool { _, e := os.Stat(p); return e == nil }
func offlineRemove(p string)      { _ = os.Remove(p) }
func offlineTimestamp() []byte    { return []byte(time.Now().UTC().Format(time.RFC3339Nano)) }
func EstimateOfflineCompactMS(s DBStats) uint64 {
	return uint64(max(int64(500), max(int64(0), s.SizeBytes()-s.FreeBytes())*1000/offlineBytesPerSecond))
}
func RequestCompaction(db string) error {
	if e := CheckCompactionProfile(db); e != nil {
		return e
	}
	offlineRemove(db + offlineFailedSuffix)
	if e := os.WriteFile(db+offlineRequestSuffix, offlineTimestamp(), 0600); e != nil {
		return fmt.Errorf("compaction request: %w", e)
	}
	return nil
}
func CancelCompactionRequest(db string) bool {
	if CheckCompactionProfile(db) != nil {
		return false
	}
	_ = os.WriteFile(db+offlineFailedSuffix, []byte("cancelled"), 0600)
	return os.Remove(db+offlineRequestSuffix) == nil
}
func CompactionScheduled(db string, s DBStats) bool {
	return offlineExists(db+offlineRequestSuffix) || (NeedsCompaction(s) && !offlineExists(db+offlineFailedSuffix) && s.SizeBytes()-s.FreeBytes() <= BootOfflineCompactMaxLiveBytes)
}
func offlineSyncDir(db string) {
	i := strings.LastIndexByte(db, '/')
	p := "."
	if i >= 0 {
		p = db[:i]
		if p == "" {
			p = "/"
		}
	}
	d, e := os.Open(p)
	if e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
func offlineMove(from, to string) error {
	e := os.Rename(from, to)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	return e
}
func offlineRollback(db string) error {
	if offlineExists(db + offlinePreSuffix) {
		for _, s := range []string{"-wal", "-shm", ""} {
			offlineRemove(db + s)
		}
		if e := os.Rename(db+offlinePreSuffix, db); e != nil {
			return e
		}
	}
	for _, s := range []string{"-wal", "-shm"} {
		if e := offlineMove(db+offlinePreSuffix+s, db+s); e != nil {
			return e
		}
	}
	if e := os.Remove(db + offlineSwapSuffix); e != nil && !errors.Is(e, os.ErrNotExist) {
		return fmt.Errorf("offline compact: remove rollback marker: %w", e)
	}
	offlineSyncDir(db)
	return nil
}

// OfflineCompactionPending treats any marker entry as rollback authority. Inspect
// errors must not look like absence: stale-backup cleanup would destroy recovery.
func OfflineCompactionPending(db string) (bool, error) {
	_, e := os.Lstat(db + offlineSwapSuffix)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, fmt.Errorf("offline compact: inspect swap marker: %w", e)
	}
	return true, nil
}

func ConfirmOfflineCompaction(db string) bool {
	confirmed, _ := ConfirmOfflineCompactionChecked(db)
	return confirmed
}

// ConfirmOfflineCompactionChecked distinguishes an ordinary boot with no swap
// from failure to revoke rollback authority. The caller must close its new pool
// and refuse writes on error; the old copy remains available for recovery.
func ConfirmOfflineCompactionChecked(db string) (bool, error) {
	if e := CheckCompactionProfile(db); e != nil {
		return false, e
	}
	pending, e := OfflineCompactionPending(db)
	if e != nil || !pending {
		return false, e
	}
	// Marker first: an interrupted confirmation must never restore an old schema.
	if e := os.Remove(db + offlineSwapSuffix); e != nil {
		return false, fmt.Errorf("offline compact: confirm swap: %w", e)
	}
	for _, s := range []string{"", "-wal", "-shm"} {
		offlineRemove(db + offlinePreSuffix + s)
	}
	offlineSyncDir(db)
	return true, nil
}
func OfflineCompactAtBoot(ctx context.Context, db string) OfflineOutcome {
	return offlineCompactWith(ctx, db, AutoCompactMinFreeBytes, nil)
}
func offlineCompactWith(ctx context.Context, db string, minFree int64, phase func(string) error) OfflineOutcome {
	skip := func(e error) OfflineOutcome { return OfflineOutcome{Kind: OfflineSkipped, Reason: e.Error()} }
	if e := CheckCompactionProfile(db); e != nil {
		return skip(e)
	}
	if ctx == nil {
		return skip(errors.New("offline compact: explicit lifetime is required"))
	}
	if e := ctx.Err(); e != nil {
		return skip(e)
	}
	pending, e := OfflineCompactionPending(db)
	if e != nil {
		return skip(e)
	}
	if pending {
		if e := offlineRollback(db); e != nil {
			return skip(fmt.Errorf("roll back failed: %w", e))
		}
		_ = os.WriteFile(db+offlineFailedSuffix, []byte("rolled back"), 0600)
		offlineRemove(db + offlineRequestSuffix)
		return OfflineOutcome{Kind: OfflineRolledBack}
	}
	offlineRemove(db + offlinePreSuffix)
	offlineRemove(db + offlineTmpSuffix)
	if !offlineExists(db) {
		return OfflineOutcome{Kind: OfflineNotNeeded}
	}
	requested := offlineExists(db + offlineRequestSuffix)
	out, e := offlineCompactInner(ctx, db, requested, minFree, phase)
	if e != nil {
		offlineRemove(db + offlineTmpSuffix)
		offlineRemove(db + offlineRequestSuffix)
		_ = os.WriteFile(db+offlineFailedSuffix, []byte(e.Error()), 0600)
		return skip(e)
	}
	if requested && out.Kind != OfflineSkipped {
		offlineRemove(db + offlineRequestSuffix)
	}
	return out
}
func offlineRaw(ctx context.Context, p string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{"mode": {"rw"}, "_busy_timeout": {"5000"}}
	u.RawQuery = q.Encode()
	d, e := sql.Open("sqlite3", u.String())
	if e == nil {
		d.SetMaxOpenConns(1)
		d.SetMaxIdleConns(1)
		e = d.PingContext(ctx)
	}
	if e != nil {
		if d != nil {
			_ = d.Close()
		}
		return nil, fmt.Errorf("offline compact: open: %w", e)
	}
	return d, nil
}
func offlineStats(ctx context.Context, d *sql.DB) (s DBStats, e error) {
	for _, p := range []struct {
		name  string
		value *int64
	}{{"page_size", &s.PageSize}, {"page_count", &s.PageCount}, {"freelist_count", &s.FreelistCount}, {"auto_vacuum", &s.AutoVacuum}} {
		if e = d.QueryRowContext(ctx, "PRAGMA "+p.name).Scan(p.value); e != nil {
			return s, fmt.Errorf("offline compact: read: %w", e)
		}
	}
	return
}

type offlineTableCount struct {
	Name  string
	Count int64
}
type offlineFingerprintValue struct {
	Schema string
	Counts []offlineTableCount
}

func offlineFingerprint(ctx context.Context, d *sql.DB) (f offlineFingerprintValue, e error) {
	rows, e := d.QueryContext(ctx, "SELECT name, COALESCE(sql, '') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name")
	if e != nil {
		return f, fmt.Errorf("offline compact: schema: %w", e)
	}
	virtual := map[string]bool{}
	var text []string
	for rows.Next() {
		var n, s string
		if e = rows.Scan(&n, &s); e != nil {
			break
		}
		virtual[n] = virtual[n] || strings.Contains(strings.ToUpper(s), "VIRTUAL TABLE")
		text = append(text, n+"\x01"+s)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return f, fmt.Errorf("offline compact: schema: %w", e)
	}
	f.Schema = strings.Join(text, "\x02")
	rows, e = d.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if e != nil {
		return f, fmt.Errorf("offline compact: tables: %w", e)
	}
	var tables []string
	for rows.Next() {
		var n string
		if e = rows.Scan(&n); e != nil {
			break
		}
		tables = append(tables, n)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return f, fmt.Errorf("offline compact: tables: %w", e)
	}
	for _, n := range tables {
		if virtual[n] {
			continue
		}
		v := offlineTableCount{Name: n}
		if e = d.QueryRowContext(ctx, `SELECT count(*) FROM "`+strings.ReplaceAll(n, `"`, `""`)+`"`).Scan(&v.Count); e != nil {
			return f, fmt.Errorf("offline compact: read: %w", e)
		}
		f.Counts = append(f.Counts, v)
	}
	return f, nil
}
func offlineCompactInner(ctx context.Context, db string, requested bool, minFree int64, phase func(string) error) (OfflineOutcome, error) {
	started := time.Now()
	fail := func(what string, e error) (OfflineOutcome, error) {
		return OfflineOutcome{}, fmt.Errorf("offline compact: %s: %w", what, e)
	}
	step := func(name string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if phase != nil {
			return phase(name)
		}
		return nil
	}
	src, e := offlineRaw(ctx, db)
	if e != nil {
		return OfflineOutcome{}, e
	}
	defer src.Close()
	before, e := offlineStats(ctx, src)
	if e != nil {
		return OfflineOutcome{}, e
	}
	live := before.SizeBytes() - before.FreeBytes()
	if !requested {
		if !needsCompactionOver(before, minFree) || offlineExists(db+offlineFailedSuffix) {
			return OfflineOutcome{Kind: OfflineNotNeeded}, nil
		}
		if live > BootOfflineCompactMaxLiveBytes {
			return OfflineOutcome{Kind: OfflineSkipped, Reason: fmt.Sprintf("%d bytes of live data — use Settings ▸ Database storage to compact", live)}, nil
		}
	}
	if _, e = src.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); e != nil {
		return fail("checkpoint", e)
	}
	tmp := db + offlineTmpSuffix
	offlineRemove(tmp)
	if _, e = src.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL"); e != nil {
		return fail("auto_vacuum", e)
	}
	// SQLite accepts an existing empty VACUUM INTO target. Create it
	// exclusively with owner-only mode BEFORE SQLite writes any state: a
	// chmod after VACUUM leaves a readable copy window under umask022.
	output, createErr := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if createErr != nil {
		return fail("create copy", createErr)
	}
	if e = output.Close(); e != nil {
		return fail("close empty copy", e)
	}
	if e = step("copy_created"); e != nil {
		return fail("copy created", e)
	}
	if _, e = src.ExecContext(ctx, "VACUUM INTO ?", tmp); e != nil {
		return fail("vacuum into", e)
	}
	if e = step("copy_written"); e != nil {
		return fail("copy written", e)
	}
	// Retain the private-file boundary when reopening or renaming the copy.
	if e = os.Chmod(tmp, 0600); e != nil {
		return fail("copy permissions", e)
	}
	if e = step("copied"); e != nil {
		return fail("copied", e)
	}
	want, e := offlineFingerprint(ctx, src)
	if e != nil {
		return OfflineOutcome{}, e
	}
	if e = src.Close(); e != nil {
		return fail("close", e)
	}
	copy, e := offlineRaw(ctx, tmp)
	if e != nil {
		return OfflineOutcome{}, e
	}
	defer copy.Close()
	var check string
	if e = copy.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); e != nil {
		return fail("quick_check", e)
	}
	if check != "ok" {
		return OfflineOutcome{}, fmt.Errorf("offline compact: copy failed quick_check: %s", check)
	}
	after, e := offlineStats(ctx, copy)
	if e != nil {
		return OfflineOutcome{}, e
	}
	if after.AutoVacuum != 2 {
		if _, e = copy.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL"); e != nil {
			return fail("copy auto_vacuum", e)
		}
		if _, e = copy.ExecContext(ctx, "VACUUM"); e != nil {
			return fail("copy vacuum", e)
		}
		after, e = offlineStats(ctx, copy)
		if e != nil {
			return OfflineOutcome{}, e
		}
	}
	got, e := offlineFingerprint(ctx, copy)
	if e != nil {
		return OfflineOutcome{}, e
	}
	if e = copy.Close(); e != nil {
		return fail("close copy", e)
	}
	if !reflect.DeepEqual(got, want) {
		return OfflineOutcome{}, errors.New("offline compact: the copy does not match the original (schema or row counts)")
	}
	f, e := os.Open(tmp)
	if e != nil {
		return fail("fsync copy", e)
	}
	e = f.Sync()
	_ = f.Close()
	if e != nil {
		return fail("fsync copy", e)
	}
	if m, e := os.Stat(db + "-wal"); e == nil && m.Size() > 0 {
		return OfflineOutcome{}, errors.New("offline compact: the WAL was not folded in; left the file untouched")
	}
	if e = step("verified"); e != nil {
		return fail("verified", e)
	}
	if e = os.WriteFile(db+offlineSwapSuffix, offlineTimestamp(), 0600); e != nil {
		return fail("marker", e)
	}
	if e = step("marked"); e != nil {
		return fail("marked", e)
	}
	for _, s := range []string{"-wal", "-shm"} {
		if e = offlineMove(db+s, db+offlinePreSuffix+s); e != nil {
			return fail("move wal", e)
		}
	}
	if e = os.Rename(db, db+offlinePreSuffix); e != nil {
		_ = offlineRollback(db)
		return fail("rename original", e)
	}
	if e = step("original_moved"); e != nil {
		return fail("original_moved", e)
	}
	if e = os.Rename(tmp, db); e != nil {
		_ = offlineRollback(db)
		return fail("rename copy", e)
	}
	offlineSyncDir(db)
	if e = step("swapped"); e != nil {
		return fail("swapped", e)
	}
	return OfflineOutcome{Kind: OfflineCompacted, Report: &CompactReport{BeforeBytes: before.SizeBytes(), AfterBytes: after.SizeBytes(), FreedBytes: max(int64(0), before.SizeBytes()-after.SizeBytes()), DurationMS: uint64(time.Since(started).Milliseconds()), AutoVacuum: after.AutoVacuum}}, nil
}
