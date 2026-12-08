package state

import (
	"context"
	"crypto/sha512"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Build a historical SQLx fixture without using the production migrator.
func historical(t *testing.T, last int) (*sql.DB, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "otto.db")
	d, e := sql.Open("sqlite3", "file:"+p+"?_foreign_keys=on&_txlock=immediate")
	if e != nil {
		t.Fatal(e)
	}
	d.SetMaxOpenConns(1)
	_, e = d.Exec("CREATE TABLE _sqlx_migrations(version BIGINT PRIMARY KEY,description TEXT NOT NULL,installed_on TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,success BOOLEAN NOT NULL,checksum BLOB NOT NULL,execution_time BIGINT NOT NULL)")
	if e != nil {
		t.Fatal(e)
	}
	files, e := os.ReadDir("migrations")
	if e != nil {
		t.Fatal(e)
	}
	for _, f := range files {
		v, _ := strconv.Atoi(strings.Split(f.Name(), "_")[0])
		if v > last {
			continue
		}
		b, e := os.ReadFile(filepath.Join("migrations", f.Name()))
		if e != nil {
			t.Fatal(e)
		}
		tx, e := d.Begin()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = tx.Exec(string(b)); e != nil {
			tx.Rollback()
			t.Fatalf("fixture %s: %v", f.Name(), e)
		}
		sum := sha512.Sum384(b)
		desc := strings.ReplaceAll(strings.TrimSuffix(strings.SplitN(f.Name(), "_", 2)[1], ".sql"), "_", " ")
		_, e = tx.Exec("INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time)VALUES(?,?,1,?,0)", v, desc, sum[:])
		if e != nil {
			t.Fatal(e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	t.Cleanup(func() { d.Close() })
	return d, p
}
func seedPre13(t *testing.T, d *sql.DB) {
	t.Helper()
	_, e := d.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','hash','U',1,'2026-01-01T00:00:00Z');
 INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','W','/tmp','2026-01-01T00:00:00Z');
 INSERT INTO improvement_runs(id,workspace_id,trigger,status,started_at)VALUES('r','w','manual','done','2026-01-01T00:00:00Z');
 INSERT INTO improvement_edits(id,run_id,workspace_id,target,target_ref,target_path,kind,risk,status,rationale,evidence_json,before_content,after_content,applied_at,actor,created_at)VALUES('e','r','w','skill','example','/tmp/example','modify','low','applied','Reason','["session"]','Before café','After text',NULL,'u','2026-01-01T00:00:00Z');`)
	if e != nil {
		t.Fatal(e)
	}
}
func TestHistoricalUpgradePreservesEditAndSnapshot(t *testing.T) {
	d, p := historical(t, 12)
	seedPre13(t, d)
	var expected string
	if e := d.QueryRow("SELECT json_array(" + editColumns + ") FROM improvement_edits WHERE id='e'").Scan(&expected); e != nil {
		t.Fatal(e)
	}
	d.Close()
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var actual string
	if e := s.Reader.QueryRow("SELECT json_array(" + editColumns + ") FROM improvement_edits WHERE id='e'").Scan(&actual); e != nil || actual != expected {
		t.Fatalf("edit column parity: got %q want %q err %v", actual, expected, e)
	}
	rows, e := s.Reader.Query("PRAGMA foreign_key_check")
	if e != nil {
		t.Fatal(e)
	}
	if rows.Next() {
		rows.Close()
		t.Fatal("foreign key violation after upgrade")
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	rows.Close()
	var before, after string
	if e = s.Reader.QueryRow("SELECT before_content,after_content FROM improvement_edits WHERE id='e'").Scan(&before, &after); e != nil || before != "Before café" || after != "After text" {
		t.Fatalf("edit lost: %q %q %v", before, after, e)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM sqlite_master WHERE name='_otto_pre13_improvement_edits'") != 0 {
		t.Fatal("successful restore left stash")
	}
	names, e := filepath.Glob(filepath.Join(filepath.Dir(p), "backups", "otto.db.pre-12-*"))
	if e != nil || len(names) != 1 {
		t.Fatal("missing before image", names, e)
	}
	snap, e := sql.Open("sqlite3", "file:"+names[0]+"?mode=ro")
	if e != nil {
		t.Fatal(e)
	}
	defer snap.Close()
	if scalar(t, snap, "SELECT max(version) FROM _sqlx_migrations") != 12 {
		t.Fatal("snapshot was taken after migrations")
	}
}
func TestPre13PreservationFailureStopsBeforeDestructiveMigration(t *testing.T) {
	d, p := historical(t, 12)
	seedPre13(t, d)
	_, e := d.Exec("CREATE VIEW _otto_pre13_improvement_edits AS SELECT * FROM improvement_edits")
	if e != nil {
		t.Fatal(e)
	}
	d.Close()
	s, e := Open(context.Background(), p)
	if e == nil {
		s.Close()
		t.Fatal("rescue failure accepted")
	}
	d, e = sql.Open("sqlite3", "file:"+p)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if scalar(t, d, "SELECT count(*) FROM improvement_edits") != 1 || scalar(t, d, "SELECT count(*) FROM _sqlx_migrations WHERE version=13") != 0 {
		t.Fatal("destructive migration ran despite rescue failure")
	}
}
func TestDescriptionGuardedRenumberRepair(t *testing.T) {
	for _, move := range []struct {
		old, new int
		desc     string
	}{{103, 105, "vault docs"}, {104, 106, "vault docs runs"}, {115, 121, "sessions transcript path"}, {116, 122, "agent tasks source"}, {117, 123, "transcript index"}, {116, 119, "resource access"}, {117, 120, "database changes"}, {115, 124, "product epic tree"}} {
		t.Run(fmt.Sprint(move.new), func(t *testing.T) {
			// A raced branch applied the renamed file in place of main's
			// old-number file. Starting from current schema and deleting only
			// a ledger row would incorrectly retain the unapplied main DDL.
			d, p := historical(t, move.old-1)
			ms, e := migrations()
			if e != nil {
				t.Fatal(e)
			}
			for _, m := range ms {
				if m.version == int64(move.new) || (move.new == 106 && m.version == 105) {
					if e = applyMigration(context.Background(), d, m); e != nil {
						t.Fatal(e)
					}
				}
			}
			_, e = d.Exec("UPDATE _sqlx_migrations SET version=? WHERE version=?", move.old, move.new)
			if e != nil {
				t.Fatal(e)
			}
			d.Close()
			s, e := Open(context.Background(), p)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			if scalar(t, s.Reader, fmt.Sprintf("SELECT count(*) FROM _sqlx_migrations WHERE version=%d AND description='%s'", move.new, move.desc)) != 1 {
				t.Fatal("repair missing")
			}
		})
	}
}

func TestInterruptedPre13RestoreRetainsAndRetries(t *testing.T) {
	ctx := context.Background()
	d, p := historical(t, 12)
	seedPre13(t, d)
	if e := preparePre13(ctx, d); e != nil {
		t.Fatal(e)
	}
	if e := restorePre13(ctx, d); e == nil {
		t.Fatal("restored before13")
	}
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range ms {
		if m.version == 13 {
			if e = applyMigration(ctx, d, m); e != nil {
				t.Fatal(e)
			}
		}
	}
	if scalar(t, d, "SELECT count(*) FROM improvement_edits") != 0 {
		t.Fatal("historical13 fixture did not cascade")
	}
	if e = preparePre13(ctx, d); e != nil {
		t.Fatal(e)
	}
	_, e = d.Exec("CREATE TRIGGER reject_edit BEFORE INSERT ON improvement_edits BEGIN SELECT RAISE(ABORT,'injected');END")
	if e != nil {
		t.Fatal(e)
	}
	if e = restorePre13(ctx, d); e == nil {
		t.Fatal("restore injection ineffective")
	}
	if scalar(t, d, "SELECT count(*) FROM _otto_pre13_improvement_edits") != 1 {
		t.Fatal("rescue lost")
	}
	_, e = d.Exec("DROP TRIGGER reject_edit;INSERT INTO improvement_edits SELECT * FROM _otto_pre13_improvement_edits;UPDATE improvement_edits SET after_content='user change'")
	if e != nil {
		t.Fatal(e)
	}
	if e = restorePre13(ctx, d); e == nil {
		t.Fatal("conflicting row accepted")
	}
	if scalar(t, d, "SELECT count(*) FROM _otto_pre13_improvement_edits") != 1 {
		t.Fatal("conflicting rescue lost")
	}
	_, e = d.Exec("DELETE FROM improvement_edits")
	if e != nil {
		t.Fatal(e)
	}
	d.Close()
	s, e := Open(ctx, p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if scalar(t, s.Reader, "SELECT count(*) FROM improvement_edits") != 1 {
		t.Fatal("retry failed")
	}
}
func TestMissingParentRetainsRescue(t *testing.T) {
	ctx := context.Background()
	d, _ := historical(t, 12)
	seedPre13(t, d)
	if e := preparePre13(ctx, d); e != nil {
		t.Fatal(e)
	}
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	for _, m := range ms {
		if m.version == 13 {
			if e = applyMigration(ctx, d, m); e != nil {
				t.Fatal(e)
			}
		}
	}
	if _, e = d.Exec("DELETE FROM improvement_runs"); e != nil {
		t.Fatal(e)
	}
	if e = restorePre13(ctx, d); e == nil {
		t.Fatal("missing parent accepted")
	}
	if scalar(t, d, "SELECT count(*) FROM _otto_pre13_improvement_edits") != 1 {
		t.Fatal("rescue lost")
	}
}
func TestMigrationFailureRollsBackDDLAndLedger(t *testing.T) {
	d, _ := historical(t, 1)
	m := migration{version: 2, description: "injected", body: []byte("CREATE TABLE rollback_probe(id);INSERT INTO absent_table VALUES(1);")}
	if e := applyMigration(context.Background(), d, m); e == nil {
		t.Fatal("invalid SQL accepted")
	}
	if scalar(t, d, "SELECT count(*) FROM sqlite_master WHERE name='rollback_probe'") != 0 || scalar(t, d, "SELECT count(*) FROM _sqlx_migrations WHERE version=2") != 0 {
		t.Fatal("partial migration committed")
	}
}
func TestSnapshotRetentionAndInterruptedSweep(t *testing.T) {
	ctx := context.Background()
	d, p := historical(t, 12)
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	dir := filepath.Join(filepath.Dir(p), "backups")
	if e = os.MkdirAll(dir, 0755); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"otto.db.pre-99-20000101T000000Z", "otto.db.pre-1-20010101T000000Z", "otto.db.pre-2-20020101T000000Z", "otto.db.pre-3-20030101T000000Z", "otto.db.pre-12-interrupted.partial", "unrelated"} {
		if e = os.WriteFile(filepath.Join(dir, name), []byte("fixture"), 0644); e != nil {
			t.Fatal(e)
		}
	}
	if e = snapshot(ctx, d, p, ms); e != nil {
		t.Fatal(e)
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	for _, f := range entries {
		if validSnapshotName("otto.db", f.Name()) {
			count++
		}
		if strings.HasSuffix(f.Name(), ".partial") {
			t.Fatal("partial retained")
		}
	}
	if count != 3 {
		t.Fatalf("snapshots=%d", count)
	}
	if _, e = os.Stat(filepath.Join(dir, "unrelated")); e != nil {
		t.Fatal("unrelated file pruned")
	}
	if _, e = os.Stat(filepath.Join(dir, "otto.db.pre-99-20000101T000000Z")); !os.IsNotExist(e) {
		t.Fatal("retained by version instead of time")
	}
	if st, e := os.Stat(dir); e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("backup directory exposed")
	}
}

func TestSnapshotFailureDoesNotAbortUpgrade(t *testing.T) {
	d, p := historical(t, 12)
	seedPre13(t, d)
	d.Close()
	if e := os.WriteFile(filepath.Join(filepath.Dir(p), "backups"), []byte("caller file"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if scalar(t, s.Reader, "SELECT count(*) FROM improvement_edits") != 1 {
		t.Fatal("rescue bypassed after snapshot failure")
	}
}
func TestCurrentSchemaSweepsInterruptedPartial(t *testing.T) {
	s, p := openTest(t)
	s.Close()
	dir := filepath.Join(filepath.Dir(p), "backups")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	partial := filepath.Join(dir, "otto.db.pre-12-old.partial")
	if e := os.WriteFile(partial, []byte("interrupted"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = os.Stat(partial); !os.IsNotExist(e) {
		t.Fatal("partial was not swept on current-schema boot")
	}
	files, e := os.ReadDir(dir)
	if e != nil || len(files) != 0 {
		t.Fatal("unexpected restart snapshot", e)
	}
}
