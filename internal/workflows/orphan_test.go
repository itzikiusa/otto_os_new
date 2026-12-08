package workflows

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/events"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/usage/budget"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func orphanFixture(t *testing.T, clock Clock) (*Service, *Store, *events.Subscription, string) {
	t.Helper()
	store, db := workflowDB(t)
	bus, e := events.NewBus(128)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	sub := bus.Subscribe()
	t.Cleanup(sub.Close)
	budgets, e := budget.New(db, fixtureSpend{})
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	service, e := NewService(unitServiceOptions(ServiceOptions{Store: store, Triggers: NewTriggersStore(db), Progress: NewProgressStore(db), Workspaces: workspaces.New(db), Budget: budgets, Events: bus, DataDir: dir, Lifecycle: context.Background(), MaxParallelRuns: 1, Clock: clock}))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(service.Close)
	return service, store, sub, dir
}
func orphanDefinition(t *testing.T, store *Store) Workflow {
	t.Helper()
	wf, e := store.Create(context.Background(), "w", "WF", "", "", Graph{Nodes: []Node{}, Edges: []Edge{}}, "u")
	if e != nil {
		t.Fatal(e)
	}
	return wf
}
func orphanRun(t *testing.T, store *Store, wf Workflow) WorkflowRun {
	t.Helper()
	run, e := store.CreateRun(context.Background(), wf.ID, "w", json.RawMessage(`{}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	return run
}
func TestResidualOrphanSweepSourceOriginalTwoPassPredicates(t *testing.T) {
	t.Parallel()
	s, store, sub, dir := orphanFixture(t, nil)
	ctx := context.Background()
	wf := orphanDefinition(t, store)
	orphan, driven := orphanRun(t, store, wf), orphanRun(t, store, wf)
	s.mu.Lock()
	s.owned[driven.ID] = true
	s.mu.Unlock()
	first := s.SweepOrphanedRuns(ctx, map[string]struct{}{})
	if _, ok := first[orphan.ID]; !ok {
		t.Fatal("source first includes orphan")
	}
	if _, ok := first[driven.ID]; ok {
		t.Fatal("source first excludes driven")
	}
	if store.IsCanceled(ctx, orphan.ID) {
		t.Fatal("source orphan not canceled")
	}
	row, e := store.GetRun(ctx, orphan.ID)
	if e != nil || row.Status != RunPending {
		t.Fatal("source first still pending", row, e)
	}
	runDir := filepath.Join(dir, "workflow-runs", orphan.ID)
	if e = os.MkdirAll(runDir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(runDir, "run-brief.md"), []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	s.SweepOrphanedRuns(ctx, first)
	if _, e = os.Lstat(runDir); !os.IsNotExist(e) {
		t.Fatal("source orphan run dir reaped", e)
	}
	row, e = store.GetRun(ctx, orphan.ID)
	if e != nil || row.Status != RunError || row.Error == nil || !strings.Contains(*row.Error, "lost its engine driver") || row.FinishedAt == nil {
		t.Fatal("source terminal orphan", row, e)
	}
	live, e := store.GetRun(ctx, driven.ID)
	if e != nil || live.Status != RunPending {
		t.Fatal("source driven pending", live, e)
	}
	if admitted, e := store.AdmitRunIfIdle(ctx, wf.ID, "w", json.RawMessage(`{}`), nil); e != nil || admitted != nil {
		t.Fatal("source driven holds slot", admitted, e)
	}
	if s.OrphanedRunsSwept() != 1 {
		t.Fatal("actual CAS counter", s.OrphanedRunsSwept())
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	update, ok := event.(events.WorkflowRunUpdated)
	if !ok || update.RunID != orphan.ID || update.Status != "error" || update.Rev != row.Rev || update.WaitingApproval {
		t.Fatal(event)
	}
	s.SweepOrphanedRuns(ctx, first)
	if s.OrphanedRunsSwept() != 1 {
		t.Fatal("terminal row double counted")
	}
}
func TestResidualOrphanSweepDriverReturnsAndTerminalCASWins(t *testing.T) {
	t.Parallel()
	s, store, _, _ := orphanFixture(t, nil)
	ctx := context.Background()
	wf := orphanDefinition(t, store)
	row := orphanRun(t, store, wf)
	prev := s.SweepOrphanedRuns(ctx, nil)
	s.mu.Lock()
	s.owned[row.ID] = true
	s.mu.Unlock()
	next := s.SweepOrphanedRuns(ctx, prev)
	current, e := store.GetRun(ctx, row.ID)
	if e != nil || current.Status != RunPending || len(next) != 0 || s.OrphanedRunsSwept() != 0 {
		t.Fatal(current, e, next, s.OrphanedRunsSwept())
	}
	s.mu.Lock()
	delete(s.owned, row.ID)
	s.mu.Unlock()
	first := s.SweepOrphanedRuns(ctx, next)
	if len(first) != 1 {
		t.Fatal("driver reset requires fresh grace")
	}
	if _, e = store.RequestCancel(ctx, row.ID); e != nil {
		t.Fatal(e)
	}
	s.SweepOrphanedRuns(ctx, first)
	if s.OrphanedRunsSwept() != 0 {
		t.Fatal("cancel incorrectly counted")
	}
}
func TestResidualOrphanSweepConcurrentPassesCountOnlyOneSuccessfulTransition(t *testing.T) {
	t.Parallel()
	s, store, _, _ := orphanFixture(t, nil)
	wf := orphanDefinition(t, store)
	row := orphanRun(t, store, wf)
	previous := map[string]struct{}{row.ID: {}}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() { s.SweepOrphanedRuns(context.Background(), previous) })
	}
	group.Wait()
	if s.OrphanedRunsSwept() != 1 {
		t.Fatal(s.OrphanedRunsSwept())
	}
}
func TestResidualOrphanSweepExplicitActivationClockAndClose(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	s, store, _, _ := orphanFixture(t, clock)
	wf := orphanDefinition(t, store)
	row := orphanRun(t, store, wf)
	if clock.hasTimer(60 * time.Second) {
		t.Fatal("construction activated sweep")
	}
	if e := s.StartOrphanSweep(); e != nil {
		t.Fatal(e)
	}
	if e := s.StartOrphanSweep(); e != nil {
		t.Fatal("idempotent start", e)
	}
	eventually(t, func() bool { return clock.hasTimer(60 * time.Second) })
	clock.advance(60 * time.Second)
	eventually(t, func() bool { return clock.hasTimer(60 * time.Second) })
	current, e := store.GetRun(context.Background(), row.ID)
	if e != nil || current.Status != RunPending || s.OrphanedRunsSwept() != 0 {
		t.Fatal("first pass failed grace", current, e)
	}
	clock.advance(60 * time.Second)
	eventually(t, func() bool { return s.OrphanedRunsSwept() == 1 })
	s.Close()
	if e = s.StartOrphanSweep(); e == nil {
		t.Fatal("closed service started")
	}
	if e = s.o.Store.db.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}

func TestResidualOrphanSweepListFailurePreservesPreviousAndFailedCASNeverCounts(t *testing.T) {
	t.Parallel()
	t.Run("list", func(t *testing.T) {
		s, store, _, _ := orphanFixture(t, nil)
		wf := orphanDefinition(t, store)
		run := orphanRun(t, store, wf)
		previous := map[string]struct{}{run.ID: {}}
		if e := store.db.Reader.Close(); e != nil {
			t.Fatal(e)
		}
		next := s.SweepOrphanedRuns(context.Background(), previous)
		if _, ok := next[run.ID]; !ok || s.OrphanedRunsSwept() != 0 {
			t.Fatal(next, s.OrphanedRunsSwept())
		}
		delete(next, run.ID)
		if _, ok := previous[run.ID]; !ok {
			t.Fatal("input grace set mutated")
		}
	})
	t.Run("cas", func(t *testing.T) {
		s, store, sub, _ := orphanFixture(t, nil)
		wf := orphanDefinition(t, store)
		run := orphanRun(t, store, wf)
		if e := store.db.Writer.Close(); e != nil {
			t.Fatal(e)
		}
		s.SweepOrphanedRuns(context.Background(), map[string]struct{}{run.ID: {}})
		if s.OrphanedRunsSwept() != 0 {
			t.Fatal("failed CAS counted")
		}
		row, e := store.GetRun(context.Background(), run.ID)
		if e != nil || row.Status != RunPending {
			t.Fatal(row, e)
		}
		if event, e := sub.TryRecv(); e == nil {
			t.Fatal("failed CAS emitted event", event)
		}
	})
}
func TestResidualOrphanSweepSettlesNodesClearsSkipAndPreservesUnknownWorktree(t *testing.T) {
	t.Parallel()
	s, store, sub, dir := orphanFixture(t, nil)
	ctx := context.Background()
	wf := orphanDefinition(t, store)
	run := orphanRun(t, store, wf)
	nodes := []NodeRunState{{NodeID: "done", Status: NodeSuccess}, {NodeID: "live", Status: NodeRunning}, {NodeID: "waiting", Status: NodePending}, {NodeID: "bad", Status: NodeError}}
	if _, e := store.UpdateRun(ctx, run.ID, RunRunning, nodes, nil, false); e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	s.skips[run.ID] = "live"
	s.mu.Unlock()
	keep := filepath.Join(dir, "workflow-runs", run.ID, "unknown-worktree", "uncommitted.txt")
	if e := os.MkdirAll(filepath.Dir(keep), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(keep, []byte("retain user changes"), 0600); e != nil {
		t.Fatal(e)
	}
	s.SweepOrphanedRuns(ctx, map[string]struct{}{run.ID: {}})
	row, e := store.GetRun(ctx, run.ID)
	if e != nil || len(row.Nodes) != 4 || row.Nodes[0].Status != NodeSuccess || row.Nodes[1].Status != NodeError || row.Nodes[1].Error == nil || *row.Nodes[1].Error != "interrupted by a daemon restart" || row.Nodes[2].Status != NodeSkipped || row.Nodes[3].Status != NodeError {
		t.Fatal(row, e)
	}
	s.mu.Lock()
	_, present := s.skips[run.ID]
	s.mu.Unlock()
	if present {
		t.Fatal("skip marker survived")
	}
	if data, e := os.ReadFile(keep); e != nil || string(data) != "retain user changes" {
		t.Fatal("unknown worktree destroyed", e)
	}
	event, e := sub.TryRecv()
	update, ok := event.(events.WorkflowRunUpdated)
	if e != nil || !ok || update.NodesDone != 2 || update.NodesTotal != 4 || update.Rev != row.Rev {
		t.Fatal(event, e)
	}
}
func TestResidualOrphanSweepDoesNotFollowProfileSymlinkOutsideOwnedRoot(t *testing.T) {
	t.Parallel()
	s, store, _, dir := orphanFixture(t, nil)
	wf := orphanDefinition(t, store)
	run := orphanRun(t, store, wf)
	foreign := t.TempDir()
	path := filepath.Join(foreign, run.ID)
	if e := os.Mkdir(path, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(path, "unrelated.txt")
	if e := os.WriteFile(file, []byte("outside profile"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(foreign, filepath.Join(dir, "workflow-runs")); e != nil {
		t.Fatal(e)
	}
	s.SweepOrphanedRuns(context.Background(), map[string]struct{}{run.ID: {}})
	if data, e := os.ReadFile(file); e != nil || string(data) != "outside profile" {
		t.Fatal("outside profile modified", e)
	}
}
func TestResidualOrphanSweepCloseCancelsAndJoinsPassWaitingForWriter(t *testing.T) {
	t.Parallel()
	s, store, _, _ := orphanFixture(t, nil)
	wf := orphanDefinition(t, store)
	run := orphanRun(t, store, wf)
	locked, release, holderDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(holderDone)
		_ = store.db.WithWrite(context.Background(), func(_ *sql.Tx) error { close(locked); <-release; return nil })
	}()
	<-locked
	done := make(chan struct{})
	go func() { defer close(done); s.SweepOrphanedRuns(context.Background(), map[string]struct{}{run.ID: {}}) }()
	eventually(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.admitting > 0 })
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("close did not cancel admitted DB wait")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("pass not joined")
	}
	close(release)
	<-holderDone
	if s.OrphanedRunsSwept() != 0 {
		t.Fatal("canceled CAS counted")
	}
	row, e := store.GetRun(context.Background(), run.ID)
	if e != nil || row.Status != RunPending {
		t.Fatal(row, e)
	}
}

func TestResidualOrphanSweepStartupRecoverNeverIncrementsRuntimeMetric(t *testing.T) {
	t.Parallel()
	s, store, _, _ := orphanFixture(t, nil)
	ctx := context.Background()
	wf := orphanDefinition(t, store)
	run := orphanRun(t, store, wf)
	if _, e := store.db.Writer.Exec("UPDATE workflows SET on_restart='fail' WHERE id=?", wf.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := store.UpdateRun(ctx, run.ID, RunRunning, []NodeRunState{{NodeID: "interrupted", Status: NodeRunning}}, nil, false); e != nil {
		t.Fatal(e)
	}
	_, settled, e := s.Recover(ctx)
	if e != nil || settled != 1 || s.OrphanedRunsSwept() != 0 {
		t.Fatal(settled, e, s.OrphanedRunsSwept())
	}
	row, e := store.GetRun(ctx, run.ID)
	if e != nil || row.Status != RunError {
		t.Fatal(row, e)
	}
}
func TestResidualOrphanSweepStopsRetainedSessionsThroughActualBorrowedManager(t *testing.T) {
	t.Parallel()
	s, store, _, _ := orphanFixture(t, nil)
	ctx := context.Background()
	wf := orphanDefinition(t, store)
	run := orphanRun(t, store, wf)
	manager := sessionmanager.New(sessionsrepo.New(store.db), s.o.Events, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Isolated: true})
	t.Cleanup(func() { manager.ShutdownAll(context.Background()) })
	session, e := sessionsrepo.New(store.db).Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", Kind: sessionmodel.Agent, Provider: "never-executed", CWD: t.TempDir(), Title: "Retained", CreatedBy: "u", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	if e = sessionsrepo.New(store.db).UpdateStatus(ctx, session.ID, sessionmodel.Running); e != nil {
		t.Fatal(e)
	}
	s.o.Agents = &AgentHost{Manager: manager}
	if _, e = store.UpdateRun(ctx, run.ID, RunRunning, []NodeRunState{{NodeID: "live", Status: NodeRunning, Sessions: []string{session.ID}}}, nil, false); e != nil {
		t.Fatal(e)
	}
	s.SweepOrphanedRuns(ctx, map[string]struct{}{run.ID: {}})
	row, e := manager.Get(ctx, session.ID)
	if e != nil || row.Status != sessionmodel.Exited || manager.LiveCount() != 0 || s.OrphanedRunsSwept() != 1 {
		t.Fatal(row, e, s.OrphanedRunsSwept())
	}
	s.Close()
	if _, e = manager.Get(ctx, session.ID); e != nil {
		t.Fatal("borrowed manager closed", e)
	}
}

type orphanRoundTripper func(*http.Request) (*http.Response, error)

func (f orphanRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}
func TestResidualOrphanSweepRecoveryDeliveryIsOwnedCanceledAndJoined(t *testing.T) {
	t.Parallel()
	s, store, sub, _ := orphanFixture(t, nil)
	ctx := context.Background()
	wf := orphanDefinition(t, store)
	run, e := store.CreateRun(ctx, wf.ID, "w", json.RawMessage(`{"channel":"slack","chat":"C-private","thread":"169.1"}`), nil)
	if e != nil {
		t.Fatal(e)
	}
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	client := &http.Client{Transport: orphanRoundTripper(func(request *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(request.Body)
		if request.URL.Host != "never-contact.invalid" || request.URL.Path != "/chat.postMessage" || request.Header.Get("Authorization") != "Bearer private-fixture" || !strings.Contains(string(body), "error") {
			t.Error("wrong recovery delivery", request.URL, request.Header, string(body))
		}
		row, e := store.GetRun(ctx, run.ID)
		if e != nil || row.Status != RunError || s.OrphanedRunsSwept() != 1 {
			t.Error("delivery preceded actual terminal CAS", row, e)
		}
		if event, e := sub.TryRecv(); e != nil {
			t.Error("terminal event missing before recovery delivery", event, e)
		}
		close(entered)
		<-request.Context().Done()
		close(canceled)
		<-release
		return nil, request.Context().Err()
	})}
	credentials := secrets.NewFileStore(t.TempDir())
	if e = credentials.Put("chan-bot-w-slack", "private-fixture"); e != nil {
		t.Fatal(e)
	}
	s.o.Channels = &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: channels.NewTransports(channels.TransportOptions{HTTP: client, Upload: client, SlackAPIBase: "https://never-contact.invalid"})}
	if e = s.o.Channels.Integrations.Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	s.SweepOrphanedRuns(ctx, map[string]struct{}{run.ID: {}})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("owned recovery delivery did not enter mock transport")
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not cancel recovery delivery")
	}
	select {
	case <-closed:
		t.Fatal("Close returned before delivery callback joined")
	default:
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not join mock transport")
	}
	if e = store.db.Reader.PingContext(ctx); e != nil {
		t.Fatal("borrowed store closed", e)
	}
}
