package insights

import (
	"context"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
	"time"
)

func persistedRun(t *testing.T, f *serviceFixture) (string, string) {
	t.Helper()
	u, e := identity.New(f.store).Create(context.Background(), "private-owner", "unused", "Private", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "private", CWD: ws.RootPath, CreatedBy: u.ID, Meta: []byte(`{"source":"insights"}`)})
	if e != nil {
		t.Fatal(e)
	}
	return row.ID, ws.ID
}
func TestCloseCancelsAndJoinsAdmittedActualReaderWait(t *testing.T) {
	f := newFixture(t)
	id, _ := persistedRun(t, f)
	globalActive.mu.Lock()
	globalActive.runs.Register(f.s.dir, ActiveRun{RunID: id, ReportKey: "daily:20261010_20261010", StartedAt: chronotime.Now()})
	globalActive.mu.Unlock()
	f.store.Reader.SetMaxOpenConns(1)
	conn, e := f.store.Reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	before := f.store.Reader.Stats().WaitCount
	done := make(chan error, 1)
	go func() { _, e := f.s.Active(context.Background()); done <- e }()
	until := time.Now().Add(time.Second)
	for f.store.Reader.Stats().WaitCount <= before && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if f.store.Reader.Stats().WaitCount <= before {
		t.Fatal("actual read not queued")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := f.s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := conn.Close(); e != nil {
		t.Fatal(e)
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("closed borrowed store", e)
	}
}
func TestCloseDeadlineRetainsOwnedWatcherUntilSQLArchiveJoins(t *testing.T) {
	f := newFixture(t)
	id, _ := persistedRun(t, f)
	f.store.Writer.SetMaxOpenConns(1)
	conn, e := f.store.Writer.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	f.s.mu.Lock()
	f.s.owned[id] = struct{}{}
	f.s.mu.Unlock()
	if !f.s.watch(ActiveRun{RunID: id, ReportKey: "daily:20261010_20261010", StartedAt: chronotime.Now()}, "private unlaunched session") {
		t.Fatal("watch rejected")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := f.s.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("Close lost actual SQL cleanup ownership", e)
	}
	f.s.mu.Lock()
	_, owned := f.s.owned[id]
	f.s.mu.Unlock()
	if !owned {
		t.Fatal("partial Close retired owner")
	}
	if e := conn.Close(); e != nil {
		t.Fatal(e)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if e := f.s.Close(ctx2); e != nil {
		t.Fatal(e)
	}
	row, e := f.manager.Get(context.Background(), id)
	if e != nil || !row.Archived {
		t.Fatal(row, e)
	}
}
func TestSourceHostSelectionStopsAtFirstWorkspaceAndFirstMember(t *testing.T) {
	f := newFixture(t)
	root, e := identity.New(f.store).Create(context.Background(), "zzz-root", "unused", "Root", true)
	if e != nil {
		t.Fatal(e)
	}
	member, e := identity.New(f.store).Create(context.Background(), "aaa-member", "unused", "Member", false)
	if e != nil {
		t.Fatal(e)
	}
	repo := workspaces.New(f.store)
	first, e := repo.Create(context.Background(), "First", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	second, e := repo.Create(context.Background(), "Second", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET created_at=CASE WHEN id=? THEN '2020-01-01T00:00:00+00:00' ELSE '2021-01-01T00:00:00+00:00' END`, first.ID); e != nil {
		t.Fatal(e)
	}
	if e := repo.SetMember(context.Background(), first.ID, member.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	ws, user, ok := f.s.pickHost(context.Background())
	if !ok || ws.ID != first.ID || user != member.ID {
		t.Fatal("invented root preference", ws, user, ok)
	}
	if _, e := f.store.Writer.Exec(`DELETE FROM workspace_members WHERE workspace_id=?`, first.ID); e != nil {
		t.Fatal(e)
	}
	if _, _, ok := f.s.pickHost(context.Background()); ok {
		t.Fatal("invented later-workspace fallback", second.ID)
	}
}
