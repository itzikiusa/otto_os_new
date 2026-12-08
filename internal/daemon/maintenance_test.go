package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/retention"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workflows"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type privateMaintenanceWait struct {
	duration time.Duration
	release  chan struct{}
}
type privateMaintenanceClock struct{ calls chan privateMaintenanceWait }

func (c *privateMaintenanceClock) wait(ctx context.Context, d time.Duration) bool {
	call := privateMaintenanceWait{d, make(chan struct{})}
	select {
	case c.calls <- call:
	case <-ctx.Done():
		return false
	}
	select {
	case <-call.release:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
func maintenanceWait(t *testing.T, c *privateMaintenanceClock) privateMaintenanceWait {
	t.Helper()
	select {
	case call := <-c.calls:
		return call
	case <-time.After(3 * time.Second):
		t.Fatal("maintenance pass did not finish at source wait")
		return privateMaintenanceWait{}
	}
}
func TestMaintenanceHostExplicitStartSourceCadencesPolicyReloadAndAuthCache(t *testing.T) {
	f := newUsageHostFixture(t)
	ctx := context.Background()
	clock := &privateMaintenanceClock{make(chan privateMaintenanceWait, 8)}
	repo := workflows.NewStore(f.store)
	r, e := composeMaintenance(ctx, f.store, f.tokens, f.bus, maintenanceHostOptions{Manager: f.manager, Workflows: repo, wait: clock.wait})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	prefs := settings.New(f.store)
	if e = prefs.Put(ctx, retention.SettingKey, json.RawMessage(`{"enabled":false}`)); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`INSERT INTO audit_log(id,ts,action)VALUES('maintenance-old','2000-01-01T00:00:00Z','private')`); e != nil {
		t.Fatal(e)
	}
	token, info, e := f.tokens.IssueAPIToken(ctx, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.tokens.Authenticate(ctx, token); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE auth_sessions SET expires_at='2000-01-01T00:00:00Z' WHERE id=?`, info.ID); e != nil {
		t.Fatal(e)
	}
	select {
	case <-clock.calls:
		t.Fatal("constructor activated maintenance")
	default:
	}
	var count int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE id='maintenance-old'`).Scan(&count); e != nil || count != 1 {
		t.Fatal(count, e)
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	first, second := maintenanceWait(t, clock), maintenanceWait(t, clock)
	data := first
	if data.duration != time.Hour {
		data = second
	}
	if data.duration != time.Hour || (first.duration != 24*time.Hour && second.duration != 24*time.Hour) {
		t.Fatal(first.duration, second.duration)
	}
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE id='maintenance-old'`).Scan(&count); e != nil || count != 1 {
		t.Fatal("disabled retention pruned", count, e)
	}
	if _, e = f.tokens.Authenticate(ctx, token); e == nil {
		t.Fatal("auth purge did not invalidate actual cached token despite disabled retention")
	}
	if e = prefs.Put(ctx, retention.SettingKey, json.RawMessage(`{"enabled":true,"audit_log_days":30}`)); e != nil {
		t.Fatal(e)
	}
	close(data.release)
	next := maintenanceWait(t, clock)
	if next.duration != time.Hour {
		t.Fatal(next.duration)
	}
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE id='maintenance-old'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("hourly policy not reread", count, e)
	}
	r.Close()
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
	if _, e = f.manager.Get(ctx, f.session.ID); e != nil {
		t.Fatal("borrowed manager closed", e)
	}
}
func TestMaintenanceHostWorkflowRetentionActualRowsAndLexicalContextCleanup(t *testing.T) {
	f := newUsageHostFixture(t)
	ctx := context.Background()
	clock := &privateMaintenanceClock{make(chan privateMaintenanceWait, 4)}
	repo := workflows.NewStore(f.store)
	r, e := composeMaintenance(ctx, f.store, f.tokens, f.bus, maintenanceHostOptions{Manager: f.manager, Workflows: repo, wait: clock.wait})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	wf, e := repo.Create(ctx, f.session.WorkspaceID, "private retention", "", "", workflows.Graph{}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	ids := []string{}
	for i := 0; i < 201; i++ {
		var run workflows.WorkflowRun
		e = f.store.WithWrite(ctx, func(tx *sql.Tx) error {
			var err error
			run, err = workflows.InsertRun(ctx, tx, wf.ID, f.session.WorkspaceID, json.RawMessage(`{}`), &f.owner.ID)
			return err
		})
		if e != nil {
			t.Fatal(e)
		}
		stamp := time.Date(2000, 1, 1, 0, 0, i, 0, time.UTC).Format(time.RFC3339)
		if _, e = f.store.Writer.Exec(`UPDATE workflow_runs SET status='success',started_at=?,finished_at=? WHERE id=?`, stamp, stamp, run.ID); e != nil {
			t.Fatal(e)
		}
		ids = append(ids, run.ID)
	}
	old := filepath.Join(r.dir, "workflow-context", ids[0])
	keep := filepath.Join(r.dir, "workflow-context", ids[1])
	for _, dir := range []string{old, keep} {
		if e = os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, "owned"), []byte("private"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	maintenanceWait(t, clock)
	maintenanceWait(t, clock)
	var n int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM workflow_runs WHERE workflow_id=?`, wf.ID).Scan(&n); e != nil || n != 200 {
		t.Fatal(n, e)
	}
	if _, e = os.Stat(old); !os.IsNotExist(e) {
		t.Fatal("pruned context dir remained", e)
	}
	if _, e = os.Stat(keep); e != nil {
		t.Fatal("retained context removed", e)
	}
	root := filepath.Join(t.TempDir(), "root")
	for _, bad := range []string{"../escape", "a/../b", "/absolute", "nul\x00tail"} {
		if _, ok := maintenanceContextDir(root, bad); ok {
			t.Fatal(bad)
		}
	}
	for _, safe := range []string{"a/b", "./a", "a\\b", ""} {
		if _, ok := maintenanceContextDir(root, safe); !ok {
			t.Fatal("source Unix lexical path rejected", safe)
		}
	}
}
func TestMaintenanceHostMarkerRequiredAuthoritiesAndCloseJoinsParkedPass(t *testing.T) {
	f := newUsageHostFixture(t)
	ctx := context.Background()
	repo := workflows.NewStore(f.store)
	opts := maintenanceHostOptions{Manager: f.manager, Workflows: repo}
	if r, e := composeMaintenance(nil, f.store, f.tokens, f.bus, opts); e == nil {
		r.Close()
		t.Fatal("nil lifetime")
	}
	foreign := newUsageHostFixture(t)
	if r, e := composeMaintenance(ctx, f.store, foreign.tokens, f.bus, opts); e == nil {
		r.Close()
		t.Fatal("foreign auth")
	}
	if r, e := composeMaintenance(ctx, f.store, f.tokens, f.bus, maintenanceHostOptions{Manager: foreign.manager, Workflows: repo}); e == nil {
		r.Close()
		t.Fatal("foreign manager")
	}
	r, e := composeMaintenance(ctx, f.store, f.tokens, f.bus, opts)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	if e = os.WriteFile(filepath.Join(r.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private copy"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = r.Start(ctx); e == nil {
		t.Fatal("started validation copy")
	}
	if other, e := composeMaintenance(ctx, f.store, f.tokens, f.bus, opts); e == nil {
		other.Close()
		t.Fatal("constructed validation copy")
	}
	if e = os.Remove(filepath.Join(r.dir, "OTTO_MIGRATION_VALIDATION_ONLY")); e != nil {
		t.Fatal(e)
	}
	f.store.Reader.SetMaxOpenConns(1)
	conn, e := f.store.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	baseline := f.store.Reader.Stats().WaitCount
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for f.store.Reader.Stats().WaitCount == baseline && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if f.store.Reader.Stats().WaitCount == baseline {
		conn.Close()
		t.Fatal("actual source pass did not reach pool wait")
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); r.Close() }()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		conn.Close()
		t.Fatal("Close did not cancel and join actual pass")
	}
	if e = r.Start(ctx); e == nil {
		t.Fatal("restarted closed maintenance")
	}
	conn.Close()
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
}

// Source confine_join is lexical Unix components. It neither canonicalizes a
// symlink parent nor rejects backslash filenames; final directory links are
// removed as links, preserving their target. All paths below are owned fixtures.
func TestMaintenanceHostWorkflowCleanupPreservesSourceSymlinkExceptions(t *testing.T) {
	parent := t.TempDir()
	outside := t.TempDir()
	root := filepath.Join(parent, "workflow-context")
	if e := os.Symlink(outside, root); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"owned", "a\\b", "target"} {
		if e := os.Mkdir(filepath.Join(outside, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(outside, "target"), filepath.Join(outside, "link")); e != nil {
		t.Fatal(e)
	}
	if n := maintenanceRemoveContexts(context.Background(), root, []string{"owned", "a\\b", "link", "../escape"}); n != 3 {
		t.Fatal(n)
	}
	for _, name := range []string{"owned", "a\\b", "link"} {
		if _, e := os.Lstat(filepath.Join(outside, name)); !os.IsNotExist(e) {
			t.Fatal(name, e)
		}
	}
	if _, e := os.Stat(filepath.Join(outside, "target")); e != nil {
		t.Fatal("followed final symlink", e)
	}
}

func TestMaintenanceHostPruneFailureStillPurgesCredentialsAndHousekeeps(t *testing.T) {
	f := newUsageHostFixture(t)
	ctx := context.Background()
	clock := &privateMaintenanceClock{make(chan privateMaintenanceWait, 4)}
	r, e := composeMaintenance(ctx, f.store, f.tokens, f.bus, maintenanceHostOptions{Manager: f.manager, Workflows: workflows.NewStore(f.store), wait: clock.wait})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	if _, e = state.MaintenanceCompact(ctx, f.store); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`CREATE TABLE maintenance_private_pages(v BLOB);INSERT INTO maintenance_private_pages VALUES(zeroblob(1048576));DELETE FROM maintenance_private_pages;INSERT INTO audit_log(id,ts,action)VALUES('maintenance-blocked','2000-01-01T00:00:00Z','private');CREATE TRIGGER maintenance_private_failure BEFORE DELETE ON audit_log BEGIN SELECT RAISE(ABORT,'private retention failure');END`); e != nil {
		t.Fatal(e)
	}
	stats, e := state.MaintenanceStats(ctx, f.store)
	if e != nil || stats.FreelistCount == 0 {
		t.Fatal(stats, e)
	}
	_, info, e := f.tokens.IssueAPIToken(ctx, f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE auth_sessions SET expires_at='2000-01-01T00:00:00Z' WHERE id=?`, info.ID); e != nil {
		t.Fatal(e)
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	maintenanceWait(t, clock)
	maintenanceWait(t, clock)
	var count int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE id='maintenance-blocked'`).Scan(&count); e != nil || count != 1 {
		t.Fatal("failed prune was not retained", count, e)
	}
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM auth_sessions WHERE id=?`, info.ID).Scan(&count); e != nil || count != 0 {
		t.Fatal("prune failure prevented independent credential purge", count, e)
	}
	stats, e = state.MaintenanceStats(ctx, f.store)
	if e != nil || stats.FreelistCount != 0 {
		t.Fatal("prune failure prevented actual incremental vacuum", stats, e)
	}
}
