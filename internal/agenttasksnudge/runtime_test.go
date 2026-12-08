package agenttasksnudge

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/activityrepo"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type nudgeRuntimeClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *nudgeRuntimeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}
func (c *nudgeRuntimeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}
func runtimeFixture(t *testing.T) (*Service, *state.Store, sessionmodel.Session, string) {
	t.Helper()
	return runtimeFixtureWithClock(t, nil)
}
func runtimeFixtureWithClock(t *testing.T, now func() time.Time) (*Service, *state.Store, sessionmodel.Session, string) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	cwd := t.TempDir()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','x','U',0,'2026-01-01T00:00:00+00:00')")
		if e != nil {
			return e
		}
		_, e = tx.Exec("INSERT INTO workspaces(id,name,root_path,created_at) VALUES('w','W',?,'2026-01-01T00:00:00+00:00')", cwd)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	bus, _ := events.NewBus(1024)
	t.Cleanup(bus.Close)
	repo := sessionsrepo.New(store)
	activity := activityrepo.New(store)
	manager := sessionmanager.New(repo, bus, meta.NewRegistry(nil, meta.Host{}), sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	t.Cleanup(func() { _, _, _ = manager.ShutdownForRestart(context.Background()) })
	provider := "claude"
	ws := workspaces.Workspace{ID: "w", RootPath: cwd}
	output := filepath.Join(home, "received")
	row, e := manager.Create(ctx, ws, "u", sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Meta: json.RawMessage(`{}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `stty -echo; printf 'READY'; while IFS= read -r line; do case "$line" in SHOW_APPROVAL) printf '\033[2J\033[HDo you want to proceed?';; CLEAR_APPROVAL) printf '\033[2J\033[HREADY';; *) printf '%s\n' "$line" >> "$HOME/received";; esac; done`}, CWD: &cwd, Env: [][2]string{}, NowSource: now})
	if e != nil {
		t.Fatal(e)
	}
	s, e := newService(ctx, manager, activity, bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s, store, row, output
}
func waitUntil(t *testing.T, what string, fn func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !fn() {
		if time.Now().After(end) {
			t.Fatal(what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func TestRealNudgeReadinessPermissionClaimsDeliveryAndEvents(t *testing.T) {
	t.Parallel()
	clock := &nudgeRuntimeClock{at: time.Now().Add(-UptimeFloor - TUISettle)}
	s, store, row, output := runtimeFixtureWithClock(t, clock.now)
	ctx := context.Background()
	sub := s.events.Subscribe()
	defer sub.Close()
	task, e := s.activity.InsertUserTask(ctx, row.ID, row.WorkspaceID, "a\x1b[201~b\nc", nil)
	if e != nil {
		t.Fatal(e)
	}
	if !s.SweepSession(ctx, row.ID) {
		t.Fatal("pending conservative result")
	}
	if _, e = os.Stat(output); !os.IsNotExist(e) {
		t.Fatal("young TUI received nudge")
	}
	h := s.manager.LiveHandle(row.ID)
	waitUntil(t, "fixture not drawn", func() bool { return strings.Contains(string(h.ScreenSnapshot()), "READY") })
	clock.advance(max(time.Duration(0), UptimeFloor-h.Uptime()) + TUISettle)
	if e = s.manager.Input(ctx, row.ID, []byte("SHOW_APPROVAL\n")); e != nil {
		t.Fatal(e)
	}
	waitUntil(t, "approval screen", func() bool { return approvalPending(h, row.Provider) })
	if !s.SweepSession(ctx, row.ID) {
		t.Fatal("approval pending")
	}
	if _, e = os.Stat(output); !os.IsNotExist(e) {
		t.Fatal("permission prompt auto-answered")
	}
	if e = s.manager.Input(ctx, row.ID, []byte("CLEAR_APPROVAL\n")); e != nil {
		t.Fatal(e)
	}
	waitUntil(t, "cleared screen", func() bool { return !approvalPending(h, row.Provider) })

	clock.advance(TUISettle)
	// The real observer may still classify output from the cleared permission
	// prompt as Working. Await its genuine quiet->Idle transition before relying
	// on Idle delivery, instead of racing a synthetic SQL status against it.
	quietDeadline := time.Now().Add(8 * time.Second)
	for {
		current, e := s.manager.Get(ctx, row.ID)
		if e == nil && current.Status == sessionmodel.Idle && time.Since(h.LastOutputAt()) >= 5*time.Second {
			break
		}
		if time.Now().After(quietDeadline) {
			t.Fatal("real observer did not become Idle")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE sessions SET status='idle' WHERE id=?", row.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); s.SweepSession(ctx, row.ID) }()
	}
	wg.Wait()
	want := "\x1b[200~Otto board: new task — \"a[201~b c\". Add it to your task list and do it next.\x1b[201~\n"
	waitUntil(t, "actual literal nudge", func() bool { b, _ := os.ReadFile(output); return string(b) == want })
	tasks, e := s.activity.ListTasks(ctx, row.ID)
	if e != nil || len(tasks) != 1 || tasks[0].ID != task.ID || tasks[0].NudgePending || tasks[0].NudgedAt == nil {
		t.Fatal(tasks, e)
	}
	trail, e := s.activity.ListTrail(ctx, row.ID, 100)
	if e != nil || len(trail) != 1 || trail[0].Summary != "Board task sent to agent: a\x1b[201~b\nc" {
		t.Fatal(trail, e)
	}
	found := false
	trailEvent := false
	for {
		ev, e := sub.TryRecv()
		if e != nil {
			break
		}
		if update, ok := ev.(events.TrailAppended); ok && update.SessionID == row.ID && update.Event.Summary == "Board task sent to agent: a\x1b[201~b\nc" {
			trailEvent = true
		}
		if update, ok := ev.(events.TasksUpdated); ok && update.SessionID == row.ID && len(update.Tasks) == 1 {
			found = true
		}
	}
	if !trailEvent {
		t.Error("successful task trail missing TrailAppended broadcast")
	}
	if !found {
		t.Fatal("missing tasks_updated")
	}
	if s.SweepSession(ctx, row.ID) {
		t.Fatal("empty pending set")
	}
	// A bare shell cannot receive commands even after every timing gate passes.
	if e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE sessions SET provider='shell' WHERE id=?", row.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.activity.InsertUserTask(ctx, row.ID, row.WorkspaceID, "must-not-execute", nil); e != nil {
		t.Fatal(e)
	}
	if !s.SweepAll(ctx) {
		t.Fatal("pending shell task")
	}
	b, _ := os.ReadFile(output)
	if string(b) != want {
		t.Fatal("bare shell received input")
	}

	// A fixed timer deadline must survive unrelated bus traffic; a wake while
	// otherwise idle must restore the fast tick. Durations are private clock
	// controls; production New always retains the exact15s/300s source values.
	if e = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE sessions SET provider='claude',status='idle' WHERE id=?", row.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	s.tick = 40 * time.Millisecond
	s.idle = 2 * time.Second
	s.start()
	trafficCtx, stopTraffic := context.WithCancel(ctx)
	defer stopTraffic()
	trafficDone := make(chan struct{})
	go func() {
		defer close(trafficDone)
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-trafficCtx.Done():
				return
			case <-tick.C:
				_, _ = s.events.Publish(events.SessionRenamed{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Title: "unrelated"})
			}
		}
	}()
	deadline := time.Now().Add(700 * time.Millisecond)
	for {
		b, _ := os.ReadFile(output)
		if strings.Contains(string(b), "must-not-execute") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unrelated events postponed safety deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stopTraffic()
	<-trafficDone
	// Allow delivery's400ms consumption interval and the final empty fast sweep.
	time.Sleep(500 * time.Millisecond)
	if _, e = s.activity.InsertUserTask(ctx, row.ID, row.WorkspaceID, "wake-from-idle", nil); e != nil {
		t.Fatal(e)
	}
	s.Wake()
	deadline = time.Now().Add(700 * time.Millisecond)
	for {
		b, _ := os.ReadFile(output)
		if strings.Contains(string(b), "wake-from-idle") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("wake failed to restore fast deadline")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !s.AgentRunning(ctx, row) {
		t.Fatal("actual first-class live process")
	}
	s.Close()
	if s.AgentRunning(ctx, row) {
		t.Error("closed service admitted process probe")
	}
	if s.SweepSession(ctx, row.ID) {
		t.Fatal("closed service admitted work")
	}
}
func TestBothDeferClocksAndFirstObservation(t *testing.T) {
	now := time.Now()
	wall, _ := chronotime.FromTime(now)
	created, _ := chronotime.FromTime(now.Add(-MaxDefer))
	p := activityrepo.PendingNudge{CreatedAt: created}
	if nudgeDue(sessionmodel.Working, p, now, now) {
		t.Fatal("fresh process forced by old task")
	}
	if nudgeDue(sessionmodel.Running, activityrepo.PendingNudge{CreatedAt: wall}, now.Add(-MaxDefer), now) {
		t.Fatal("new task forced by old process")
	}
	if !nudgeDue(sessionmodel.Working, p, now.Add(-MaxDefer), now) || !nudgeDue(sessionmodel.Idle, p, now, now) || nudgeDue(sessionmodel.Exited, p, now.Add(-MaxDefer), now) {
		t.Fatal("source due statuses")
	}
}

func TestFailedSubmitUnclaimsAndCloseJoinsAcceptedTask(t *testing.T) {
	t.Parallel()
	clock := &nudgeRuntimeClock{at: time.Now().Add(-UptimeFloor - TUISettle)}
	s, store, row, _ := runtimeFixtureWithClock(t, clock.now)
	ctx := context.Background()
	h := s.manager.LiveHandle(row.ID)
	waitUntil(t, "fixture output", func() bool { return len(h.Scrollback(1)) > 0 })
	clock.advance(max(time.Duration(0), UptimeFloor-h.Uptime()) + TUISettle)
	if e := store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE sessions SET status='idle' WHERE id=?", row.ID)
		return e
	}); e != nil {
		t.Fatal(e)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	humanDone := make(chan error, 1)
	go func() {
		humanDone <- s.manager.HumanSubmitTextChecked(ctx, row.ID, "u", false, "owned-human-input", func(context.Context) error { close(entered); <-release; return nil })
	}()
	<-entered
	task, e := s.activity.InsertUserTask(ctx, row.ID, row.WorkspaceID, "retry-after-cancel", nil)
	if e != nil {
		close(release)
		t.Fatal(e)
	}
	if !s.ScheduleSession(row.ID) {
		close(release)
		t.Fatal("async sweep not admitted")
	}
	waitUntil(t, "claim never committed", func() bool {
		var pending bool
		return store.Reader.QueryRow("SELECT nudge_pending FROM agent_tasks WHERE id=?", task.ID).Scan(&pending) == nil && !pending
	})
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
		close(release)
		t.Fatal("Close returned while accepted submit remained blocked")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-humanDone
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close failed to join")
	}
	tasks, e := s.activity.ListTasks(ctx, row.ID)
	if e != nil || len(tasks) != 1 || !tasks[0].NudgePending || tasks[0].NudgedAt != nil {
		t.Fatal("failed submit was not unclaimed", tasks, e)
	}
	trail, e := s.activity.ListTrail(ctx, row.ID, 100)
	if e != nil || len(trail) != 0 {
		t.Fatal("failed write fabricated delivery trail", trail, e)
	}
}
