package state

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "private", "otto.db")
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return s, p
}
func scalar(t *testing.T, d *sql.DB, q string) int {
	t.Helper()
	var n int
	if e := d.QueryRow(q).Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}

func TestFreshSchemaAndReopen(t *testing.T) {
	s, p := openTest(t)
	if n := scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE success=1"); n != 207 {
		t.Fatalf("migrations=%d", n)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=265 AND success=1") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM sqlite_schema WHERE type='table' AND name='thread_flow_presets'") != 1 {
		t.Fatal("fresh bootstrap omitted the Thread Flow table")
	}
	if n := scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=57"); n != 0 {
		t.Fatal("numbering gap lost")
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=232 AND success=1") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM pragma_table_info('mcp_servers') WHERE name='all_workspaces'") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM sqlite_schema WHERE name='mcp_server_workspaces' AND type='table'") != 1 {
		t.Fatal("fresh bootstrap omitted the canonical MCP scope migration")
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=260 AND success=1") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM ide_named_projects") != 0 ||
		scalar(t, s.Reader, "SELECT count(*) FROM sqlite_schema WHERE name='idx_ide_named_projects_owner' AND type='index'") != 1 {
		t.Fatal("fresh bootstrap omitted the named-project migration")
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=261 AND success=1") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM jenkins_controllers") != 0 ||
		scalar(t, s.Reader, "SELECT count(*) FROM sqlite_schema WHERE name='idx_jenkins_controllers_name' AND type='index'") != 1 {
		t.Fatal("fresh bootstrap omitted the Jenkins controller migration")
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=266 AND success=1") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM ide_project_environments") != 0 ||
		scalar(t, s.Reader, "SELECT count(*) FROM ide_run_configs") != 0 {
		t.Fatal("fresh bootstrap omitted the Run/Debug configuration tables")
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=267 AND success=1") != 1 ||
		scalar(t, s.Reader, "SELECT count(*) FROM pragma_table_info('workflow_runs') WHERE name IN ('hold_json','overview_json','attention')") != 3 {
		t.Fatal("fresh bootstrap omitted the workflow pause columns")
	}
	if n := scalar(t, s.Reader, "SELECT count(*) FROM users"); n != 0 {
		t.Fatal("root must not be preseeded")
	}
	for _, q := range []string{"PRAGMA foreign_keys", "PRAGMA synchronous"} {
		if scalar(t, s.Writer, q) != 1 {
			t.Fatal(q)
		}
	}
	if scalar(t, s.Writer, "PRAGMA busy_timeout") != 5000 || scalar(t, s.Writer, "PRAGMA journal_size_limit") != 67108864 {
		t.Fatal("connection pragmas")
	}
	if _, e := s.Reader.Exec("CREATE TABLE forbidden(id)"); e == nil {
		t.Fatal("reader permits writes")
	}
	// Source creates feature FTS indexes lazily, not in migrations. Verify the
	// linked engine supports MATCH without inventing feature indexes.
	if _, e := s.Writer.Exec("CREATE VIRTUAL TABLE state_fts_probe USING fts5(body);INSERT INTO state_fts_probe VALUES ('searchable café');"); e != nil {
		t.Fatal("FTS5 unavailable", e)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM state_fts_probe WHERE state_fts_probe MATCH 'searchable'") != 1 {
		t.Fatal("FTS5 match failed")
	}
	if _, e := s.Writer.Exec("DROP TABLE state_fts_probe"); e != nil {
		t.Fatal(e)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM mcp_profiles") != 5 || scalar(t, s.Reader, "SELECT count(*) FROM mcp_profiles WHERE id='full' AND is_default=1 AND locked=1 AND all_tools=1") != 1 {
		t.Fatal("builtin seed/default parity")
	}
	if _, e := s.Writer.Exec("INSERT INTO workspaces(id,name,root_path,created_at)VALUES('defaults','Defaults','/tmp','2026-01-01T00:00:00Z')"); e != nil {
		t.Fatal(e)
	}
	var settings string
	if e := s.Reader.QueryRow("SELECT settings_json FROM workspaces WHERE id='defaults'").Scan(&settings); e != nil || settings != "{}" {
		t.Fatal("JSON default", settings, e)
	}
	if _, e := s.Writer.Exec("INSERT INTO workspace_members VALUES ('missing','missing','owner')"); e == nil {
		t.Fatal("constraints missing")
	}
	if s.Writer.Stats().MaxOpenConnections != 2 || s.Reader.Stats().MaxOpenConnections != 8 {
		t.Fatal("unbounded pools")
	}
	for _, f := range []string{p, p + "-wal", p + "-shm"} {
		if st, e := os.Stat(f); e == nil && st.Mode().Perm() != 0600 {
			t.Fatalf("unsafe permissions %s: %v", f, st.Mode())
		}
	}
	if st, e := os.Stat(filepath.Dir(p)); e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("unsafe data directory")
	}
	s.Close()
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations") != 207 {
		t.Fatal("reopen duplicated migrations")
	}
	if _, e := os.Stat(filepath.Join(filepath.Dir(p), "backups")); !os.IsNotExist(e) {
		t.Fatal("no snapshot needed on ordinary restart")
	}
}
func TestChecksumFutureAndCorruption(t *testing.T) {
	s, p := openTest(t)
	if _, e := s.Writer.Exec("INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time) VALUES (999,'future',1,x'01',0)"); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal("rollback rejected future migration", e)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=999") != 1 {
		t.Fatal("future version removed")
	}
	_, e = s.Writer.Exec("UPDATE _sqlx_migrations SET checksum=x'00' WHERE version=1")
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	if s, e = Open(context.Background(), p); e == nil {
		s.Close()
		t.Fatal("modified known migration accepted")
	}
	bad := filepath.Join(t.TempDir(), "corrupt.db")
	b := []byte("not a SQLite database")
	os.WriteFile(bad, b, 0600)
	if s, e = Open(context.Background(), bad); e == nil {
		s.Close()
		t.Fatal("corruption accepted")
	}
	got, _ := os.ReadFile(bad)
	if string(got) != string(b) {
		t.Fatal("corrupt evidence changed")
	}
}
func TestConcurrentWriteAdmissionAndRollback(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec("CREATE TABLE counter(n INTEGER);INSERT INTO counter VALUES(0)"); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- s.WithWrite(ctx, func(tx *sql.Tx) error {
				var n int
				if e := tx.QueryRow("SELECT n FROM counter").Scan(&n); e != nil {
					return e
				}
				_, e := tx.Exec("UPDATE counter SET n=?", n+1)
				return e
			})
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if scalar(t, s.Reader, "SELECT n FROM counter") != 32 {
		t.Fatal("lost updates")
	}
	sentinel := errors.New("rollback")
	if e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE counter SET n=0")
		if e != nil {
			return e
		}
		return sentinel
	}); !errors.Is(e, sentinel) {
		t.Fatal(e)
	}
	if scalar(t, s.Reader, "SELECT n FROM counter") != 32 {
		t.Fatal("failed callback committed")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if e := s.WithWrite(ctx, func(*sql.Tx) error { t.Fatal("canceled callback"); return nil }); e == nil {
		t.Fatal("cancellation ignored")
	}
}

func TestReadersStayAvailableDuringWriterAndQueuedCancellation(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.WithWrite(ctx, func(tx *sql.Tx) error { close(held); <-release; return nil }) }()
	<-held
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if e := s.WithWrite(canceled, func(*sql.Tx) error { t.Error("canceled queued writer entered callback"); return nil }); e == nil {
		t.Error("queued cancellation ignored")
	}
	var n int
	e := s.Reader.QueryRowContext(ctx, "SELECT count(*) FROM _sqlx_migrations").Scan(&n)
	close(release)
	if e != nil || n != 207 {
		t.Fatalf("reader blocked or failed: %d %v", n, e)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
func TestRenumberGuardsAndDirtyLedger(t *testing.T) {
	s, p := openTest(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec("UPDATE _sqlx_migrations SET description='vault docs' WHERE version=103"); e != nil {
		t.Fatal(e)
	}
	// Destination105 already exists: repair must never overwrite it or delete103.
	if e := repairRenumbered(ctx, s.Writer); e != nil {
		t.Fatal(e)
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version IN(103,105)") != 2 {
		t.Fatal("occupied destination lost")
	}
	if _, e := s.Writer.Exec("UPDATE _sqlx_migrations SET success=0 WHERE version=1"); e != nil {
		t.Fatal(e)
	}
	s.Close()
	if s, e := Open(ctx, p); e == nil {
		s.Close()
		t.Fatal("dirty migration accepted")
	}
}
