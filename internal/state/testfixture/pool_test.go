package testfixture

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"otto/internal/state"
)

func fingerprint(t *testing.T, d *sql.DB) string {
	t.Helper()
	rows, e := d.Query(`SELECT type,name,tbl_name,sql FROM sqlite_master ORDER BY type,name`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var values [][]any
	for rows.Next() {
		var kind, name, table string
		var query sql.NullString
		if e = rows.Scan(&kind, &name, &table, &query); e != nil {
			t.Fatal(e)
		}
		values = append(values, []any{kind, name, table, query})
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(values)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func ledger(t *testing.T, d *sql.DB) map[int]string {
	t.Helper()
	rows, e := d.Query(`SELECT version,checksum FROM _sqlx_migrations WHERE success=1 ORDER BY version`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	result := map[int]string{}
	for rows.Next() {
		var version int
		var checksum []byte
		if e = rows.Scan(&version, &checksum); e != nil {
			t.Fatal(e)
		}
		result[version] = hex.EncodeToString(checksum)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return result
}
func number(t *testing.T, d *sql.DB, query string) int {
	t.Helper()
	var n int
	if e := d.QueryRow(query).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}
func TestTemplateCloneMatchesRealOpenAndChecksummedSeeds(t *testing.T) {
	pool, e := New(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { pool.Close() })
	clone, path, e := pool.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { clone.Close() })
	fresh, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "fresh.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { fresh.Close() })
	if fingerprint(t, clone.Reader) != fingerprint(t, fresh.Reader) {
		t.Fatal("cloned schema differs from real production Open")
	}
	left, right := ledger(t, clone.Reader), ledger(t, fresh.Reader)
	lb, _ := json.Marshal(left)
	rb, _ := json.Marshal(right)
	if string(lb) != string(rb) || len(left) != 207 || left[196] == "" || left[197] == "" || left[198] == "" || left[199] == "" || left[232] == "" || left[260] == "" || left[261] == "" || left[262] == "" || left[263] == "" || left[264] == "" || left[265] == "" || left[266] == "" || left[267] == "" || left[57] != "" {
		t.Fatal("clone lost SQLx checksums/version/gap")
	}
	if number(t, clone.Reader, `SELECT count(*) FROM mcp_profiles`) != 5 || number(t, clone.Reader, `SELECT count(*) FROM users`) != 0 {
		t.Fatal("committed baseline seed data differs")
	}
	for _, q := range []string{"PRAGMA foreign_keys", "PRAGMA synchronous", "PRAGMA busy_timeout", "PRAGMA journal_size_limit"} {
		if number(t, clone.Writer, q) != number(t, fresh.Writer, q) || number(t, clone.Reader, q) != number(t, fresh.Reader, q) {
			t.Fatal("clone pragma differs", q)
		}
	}
	var journal string
	if e = clone.Writer.QueryRow("PRAGMA journal_mode").Scan(&journal); e != nil || journal != "wal" {
		t.Fatal("clone lost WAL mode", e, journal)
	}
	if clone.Writer.Stats().MaxOpenConnections != 2 || clone.Reader.Stats().MaxOpenConnections != 8 {
		t.Fatal("clone bypassed production pool sizes")
	}
	if _, e = clone.Reader.Exec(`CREATE TABLE forbidden(id)`); e == nil {
		t.Fatal("clone reader is writable")
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if st, e := os.Stat(p); e == nil && st.Mode().Perm() != 0600 {
			t.Fatal("unsafe copied DB permissions", st.Mode())
		}
	}
	if st, e := os.Stat(filepath.Dir(path)); e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("unsafe clone directory")
	}
	if _, e = os.Stat(filepath.Join(filepath.Dir(path), "backups")); !os.IsNotExist(e) {
		t.Fatal("cloned initialized state unexpectedly migrated/snapshotted")
	}
}
func TestConcurrentClonesNeverShareMutableDatabaseOrWAL(t *testing.T) {
	pool, e := New(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	parent := t.TempDir()
	var wg sync.WaitGroup
	paths := make(chan string, 8)
	failures := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(value int) {
			defer wg.Done()
			s, path, e := pool.Clone(context.Background(), parent)
			if e != nil {
				failures <- e
				return
			}
			defer s.Close()
			paths <- path
			if _, e = s.Writer.Exec(`CREATE TABLE clone_only(value INTEGER);INSERT INTO clone_only VALUES(?)`, value); e != nil {
				failures <- e
				return
			}
			var got int
			if e = s.Reader.QueryRow(`SELECT value FROM clone_only`).Scan(&got); e != nil || got != value {
				failures <- fmt.Errorf("clone isolation value%d: %v", value, e)
				return
			}
			if info, e := os.Stat(path + "-wal"); e != nil || info.Size() == 0 {
				failures <- errors.New("clone did not exercise live WAL")
			}
		}(i)
	}
	wg.Wait()
	close(paths)
	close(failures)
	for e := range failures {
		t.Error(e)
	}
	seen := map[string]bool{}
	for p := range paths {
		if seen[p] {
			t.Fatal("two clones reused a database path")
		}
		seen[p] = true
	}
	if len(seen) != 8 {
		t.Fatalf("got%d clones", len(seen))
	}
	next, _, e := pool.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if number(t, next.Reader, `SELECT count(*) FROM sqlite_master WHERE name='clone_only'`) != 0 {
		t.Fatal("mutable test schema leaked back into template")
	}
}
func TestSealedTemplateRejectsWALAndTampering(t *testing.T) {
	for _, kind := range []string{"wal", "shm", "tamper", "same-size-content"} {
		t.Run(kind, func(t *testing.T) {
			pool, e := New(context.Background(), t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer pool.Close()
			if _, e = os.Stat(pool.template + "-wal"); !os.IsNotExist(e) {
				t.Fatal("template not sealed after real Open close")
			}
			if _, e = os.Stat(pool.template + "-shm"); !os.IsNotExist(e) {
				t.Fatal("template SHM still live")
			}
			if kind == "wal" || kind == "shm" {
				e = os.WriteFile(pool.template+"-"+kind, []byte("not a safe copy"), 0600)
			} else if kind == "same-size-content" {
				// Restore metadata so only the copied-byte hash can detect this.
				original, readErr := os.ReadFile(pool.template)
				if readErr != nil {
					t.Fatal(readErr)
				}
				original[len(original)-1] ^= 1
				e = os.Chmod(pool.template, 0600)
				if e == nil {
					e = os.WriteFile(pool.template, original, 0600)
				}
				if e == nil {
					e = os.Chmod(pool.template, 0400)
				}
				if e == nil {
					e = os.Chtimes(pool.template, pool.identity.ModTime(), pool.identity.ModTime())
				}
			} else {
				e = os.Chmod(pool.template, 0600)
				if e == nil {
					e = os.WriteFile(pool.template, []byte("corrupt template"), 0600)
				}
			}
			if e != nil {
				t.Fatal(e)
			}
			parent := t.TempDir()
			if s, _, e := pool.Clone(context.Background(), parent); e == nil {
				s.Close()
				t.Fatal("unsealed/corrupt template silently accepted")
			}
			entries, e := os.ReadDir(parent)
			if e != nil || len(entries) != 0 {
				t.Fatal("failed clone left partial database", e)
			}
		})
	}
}
func TestPoolCloseDoesNotCloseAlreadyIndependentClone(t *testing.T) {
	pool, e := New(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	s, _, e := pool.Clone(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = pool.Close(); e != nil {
		t.Fatal(e)
	}
	if number(t, s.Reader, `SELECT count(*) FROM _sqlx_migrations`) != 207 {
		t.Fatal("pool removal damaged active clone")
	}
	if s, _, e := pool.Clone(context.Background(), t.TempDir()); e == nil {
		s.Close()
		t.Fatal("closed pool produced clone")
	}
}
func TestFixtureCancellationAndExistingFilesRemainUntouched(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	parent := t.TempDir()
	if p, e := New(ctx, parent); e == nil {
		p.Close()
		t.Fatal("canceled template initialized")
	}
	entries, e := os.ReadDir(parent)
	if e != nil || len(entries) != 0 {
		t.Fatal("canceled constructor wrote files")
	}
	pool, e := New(context.Background(), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	sentinel := filepath.Join(parent, "user.db")
	os.WriteFile(sentinel, []byte("preserve"), 0600)
	if s, _, e := pool.Clone(ctx, parent); e == nil {
		s.Close()
		t.Fatal("canceled clone created")
	}
	b, e := os.ReadFile(sentinel)
	if e != nil || string(b) != "preserve" {
		t.Fatal("caller file overwritten")
	}
}
