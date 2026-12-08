package improve

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"sync"
	"testing"
	"time"
)

type backgroundTimer struct {
	c        chan time.Time
	mu       sync.Mutex
	stopped  bool
	duration time.Duration
}

func (t *backgroundTimer) C() <-chan time.Time { return t.c }
func (t *backgroundTimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	was := !t.stopped
	t.stopped = true
	return was
}
func (t *backgroundTimer) fire() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.stopped {
		t.c <- time.Now()
	}
}

type backgroundClock struct {
	created chan *backgroundTimer
	now     chronotime.Time
}

func newBackgroundClock() *backgroundClock {
	return &backgroundClock{created: make(chan *backgroundTimer, 100), now: chronotime.Now()}
}
func (c *backgroundClock) Now() chronotime.Time { return c.now }
func (c *backgroundClock) NewTimer(d time.Duration) BackgroundTimer {
	t := &backgroundTimer{c: make(chan time.Time, 1), duration: d}
	c.created <- t
	return t
}
func nextBackgroundTimer(t *testing.T, c *backgroundClock, d time.Duration) *backgroundTimer {
	t.Helper()
	select {
	case timer := <-c.created:
		if timer.duration != d {
			t.Fatal(timer.duration, d)
		}
		return timer
	case <-time.After(2 * time.Second):
		t.Fatal("owned timer not armed")
		return nil
	}
}
func awaitBackground(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("owned worker barrier")
	}
}
func userBackgroundWorkspace(t *testing.T, f *feedbackFixture, id string, archived bool) {
	t.Helper()
	if _, err := f.s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,settings_json,archived,created_at) VALUES(?,?,?,'{"self_improvement":{"enabled":true}}',?,?)`, id, id, f.root, archived, timestamp()); err != nil {
		t.Fatal(err)
	}
}
func TestBackgroundSchedulerSourceDueFiltersShutdownAndOwnedRun(t *testing.T) {
	t.Parallel()
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e, f := evolveEngine(t, proposalFunc(func(ctx context.Context, _, _, _ string) (Proposal, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return Proposal{}, ctx.Err()
	}))
	userBackgroundWorkspace(t, f, "due", false)
	userBackgroundWorkspace(t, f, "archived", true)
	userBackgroundWorkspace(t, f, "busy", false)
	if _, err := e.repo.createRunForTrigger(context.Background(), "busy", TriggerManual); err != nil {
		t.Fatal(err)
	}
	// Scratch also due: the scheduler must use list_user_all, never scan its root.
	if _, err := f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"enabled":true}}' WHERE id=?`, workspaces.ScratchWorkspaceID); err != nil {
		t.Fatal(err)
	}
	f.ws = "due"
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "prompt", "schedule only this owned workspace")
	clock := newBackgroundClock()
	h, err := e.StartScheduler(BackgroundOptions{Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	awaitBackground(t, entered)
	timer := nextBackgroundTimer(t, clock, 60*time.Second)
	// A later scan cannot duplicate the still-running actual row.
	timer.fire()
	_ = nextBackgroundTimer(t, clock, 60*time.Second)
	var count int
	if err = f.s.Reader.QueryRow(`SELECT count(*) FROM improvement_runs WHERE workspace_id='due'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	for _, id := range []string{workspaces.ScratchWorkspaceID, "archived"} {
		if err = f.s.Reader.QueryRow(`SELECT count(*) FROM improvement_runs WHERE workspace_id=?`, id).Scan(&count); err != nil || count != 0 {
			t.Fatal(id, count, err)
		}
	}
	h.Shutdown()
	if err = h.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
		t.Fatal("source handle shutdown must not cancel accepted run")
	default:
	}
	closed := make(chan struct{})
	go func() { _ = e.Close(context.Background()); close(closed) }()
	awaitBackground(t, canceled)
	select {
	case <-closed:
		t.Fatal("engine did not retain accepted producer")
	default:
	}
	close(release)
	awaitBackground(t, closed)
	var trigger, status string
	if err = f.s.Reader.QueryRow(`SELECT trigger,status FROM improvement_runs WHERE workspace_id='due'`).Scan(&trigger, &status); err != nil || trigger != "scheduled" || status != "failed" {
		t.Fatal(trigger, status, err)
	}
}
func TestBackgroundLiveWatchedUsesActualSessionNotEventWorkspace(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	s := evidenceSession(t, e, f, "claude")
	for _, tc := range []struct {
		kind           sessionmodel.Kind
		provider       string
		archived       bool
		meta, settings string
		want           bool
	}{
		{sessionmodel.Agent, "claude", false, `{}`, `{"self_improvement":{"enabled":false,"live_evolve":true}}`, true},
		{sessionmodel.Agent, "claude", false, `{"evolve":true}`, `{}`, true},
		{sessionmodel.Agent, "claude", false, `{"evolve":"true"}`, `{}`, false},
		{sessionmodel.Agent, "shell", false, `{"evolve":true}`, `{}`, false},
		{sessionmodel.Connection, "claude", false, `{"evolve":true}`, `{}`, false},
		{sessionmodel.Agent, "claude", true, `{"evolve":true}`, `{}`, false},
	} {
		if _, err := f.s.Writer.Exec(`UPDATE sessions SET kind=?,provider=?,archived=?,meta_json=? WHERE id=?`, tc.kind, tc.provider, tc.archived, tc.meta, s.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.Writer.Exec(`UPDATE workspaces SET settings_json=? WHERE id=?`, tc.settings, f.ws); err != nil {
			t.Fatal(err)
		}
		got := e.liveWatched(ctx, s.ID)
		if got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if TriggerLive != "live" {
		t.Fatal(TriggerLive)
	}
}
func TestBackgroundLiveDebounceRechecksGenerationAndRetainsFollowup(t *testing.T) {
	t.Parallel()
	entered, release, second := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	calls := 0
	e, f := evolveEngine(t, proposalFunc(func(ctx context.Context, _, _, _ string) (Proposal, error) {
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return Proposal{}, ctx.Err()
			}
		} else if n == 2 {
			close(second)
		} else {
			return Proposal{}, errors.New("unexpected extra provider")
		}
		return Proposal{RunSummary: "learned"}, nil
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "prompt", "first correction")
	if _, err := f.s.Writer.Exec(`UPDATE sessions SET status='idle',meta_json='{"evolve":true}' WHERE id=?`, s.ID); err != nil {
		t.Fatal(err)
	}
	clock := newBackgroundClock()
	h, err := e.StartLiveEvolver(BackgroundOptions{Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { h.Shutdown(); _ = h.Wait(context.Background()) }()
	publish := func(status sessionmodel.Status) {
		t.Helper()
		if _, err := f.bus.Publish(events.SessionStatus{SessionID: s.ID, WorkspaceID: "wrong-event-workspace", Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	publish(sessionmodel.Idle)
	stale := nextBackgroundTimer(t, clock, 30*time.Second)
	publish(sessionmodel.Working)
	publish(sessionmodel.Idle)
	current := nextBackgroundTimer(t, clock, 30*time.Second)
	stale.fire()
	current.fire()
	awaitBackground(t, entered)
	trailEvidence(t, f, s, "user", "prompt", "followup correction during analysis")
	publish(sessionmodel.Working)
	publish(sessionmodel.Idle)
	during := nextBackgroundTimer(t, clock, 30*time.Second)
	during.fire()
	close(release)
	followup := nextBackgroundTimer(t, clock, 30*time.Second)
	followup.fire()
	awaitBackground(t, second)
	h.Shutdown()
	if err = h.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatal(calls)
	}
}
func TestBackgroundLiveShutdownStopsTimersAndEngineClosesAdmission(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	s := evidenceSession(t, e, f, "claude")
	if err := e.sessions.SetMeta(context.Background(), s.ID, json.RawMessage(`{"evolve":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Writer.Exec(`UPDATE sessions SET status='idle' WHERE id=?`, s.ID); err != nil {
		t.Fatal(err)
	}
	clock := newBackgroundClock()
	h, err := e.StartLiveEvolver(BackgroundOptions{Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.bus.Publish(events.SessionStatus{SessionID: s.ID, WorkspaceID: f.ws, Status: sessionmodel.Idle})
	timer := nextBackgroundTimer(t, clock, 30*time.Second)
	h.Shutdown()
	if err = h.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	timer.mu.Lock()
	stopped := timer.stopped
	timer.mu.Unlock()
	if !stopped {
		t.Fatal("owned debounce timer survived shutdown")
	}
	if err = e.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = e.StartScheduler(BackgroundOptions{Clock: clock}); err == nil {
		t.Fatal("admitted after engine close")
	}
	if _, err = e.StartLiveEvolver(BackgroundOptions{Clock: clock}); err == nil {
		t.Fatal("admitted after engine close")
	}
}

func TestBackgroundLiveSourceClosedBusDoesNotRetirePendingArm(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	e, f := evolveEngine(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		close(entered)
		return Proposal{RunSummary: "learned"}, nil
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "prompt", "pending source interaction")
	if _, err := f.s.Writer.Exec(`UPDATE sessions SET status='idle',meta_json='{"evolve":true}' WHERE id=?`, s.ID); err != nil {
		t.Fatal(err)
	}
	clock := newBackgroundClock()
	h, err := e.StartLiveEvolver(BackgroundOptions{Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Shutdown()
	_, _ = f.bus.Publish(events.SessionStatus{SessionID: s.ID, WorkspaceID: f.ws, Status: sessionmodel.Idle})
	timer := nextBackgroundTimer(t, clock, 30*time.Second)
	f.bus.Close()
	awaitBackground(t, h.supervisorDone)
	timer.fire()
	awaitBackground(t, entered)
	if err = h.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}
