package telemetrycollector

import (
	"context"
	"errors"
	"os"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type startupReader struct {
	policyReader
	entered, release chan struct{}
	once             sync.Once
}

func (r *startupReader) ListBasic(ctx context.Context) ([]processidentity.Basic, error) {
	if r.entered != nil {
		r.once.Do(func() { close(r.entered) })
		<-r.release
	}
	return r.policyReader.ListBasic(ctx)
}
func startupRuntime(t *testing.T) *ManagedRuntime {
	t.Helper()
	uid := uint32(42)
	return newManagedRuntime(&startupReader{policyReader: policyReader{rows: []processidentity.Basic{{PID: processidentity.PID(os.Getpid()), RealUID: &uid}}}})
}
func TestStartDisabledRecoveryAndPersistedScheduleWithoutNativeCalls(t *testing.T) {
	s0 := coreService(t)
	root := t.TempDir()
	dir := filepath.Join(root, "telemetry")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "analysis.json"), []byte(`{"suggestions":[],"schedule_started_at":123}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := startWithRuntime(context.Background(), s0.engine, root, telemetry.DefaultConfig(), startupRuntime(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if s.Status().Enabled || s.Status().CollectorReady || s.Status().LastError != nil {
		t.Fatal(s.Status())
	}
	if s.persisted.ScheduleStartedAt == nil || *s.persisted.ScheduleStartedAt != 123 {
		t.Fatal(s.persisted)
	}
	cfg := s.Config()
	cfg.Enabled = true
	if err = s.Configure(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if n := s.Status().NextAnalysisAt; n == nil || *n != 3723 {
		t.Fatal(s.Status())
	}
	// Immediately disable: old schedule remains persisted across opt-out/restart.
	if err = s.Configure(context.Background(), telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if n := loadPersisted(dir).ScheduleStartedAt; n == nil || *n != 123 {
		t.Fatal(n)
	}
}
func TestStartCanceledRecoveryReturnsReachableOwnerUntilCleanupJoins(t *testing.T) {
	s0 := coreService(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "telemetry"), 0700); err != nil {
		t.Fatal(err)
	}
	uid := uint32(42)
	r := &startupReader{entered: make(chan struct{}), release: make(chan struct{}), policyReader: policyReader{rows: []processidentity.Basic{{PID: processidentity.PID(os.Getpid()), RealUID: &uid}}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		s   *Service
		err error
	}
	out := make(chan result, 1)
	go func() {
		s, err := startWithRuntime(ctx, s0.engine, root, telemetry.DefaultConfig(), newManagedRuntime(r))
		out <- result{s, err}
	}()
	<-r.entered
	cancel()
	got := <-out
	if got.s == nil || !errors.Is(got.err, context.Canceled) {
		t.Fatal(got)
	}
	short, done := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer done()
	if err := got.s.Close(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("lost startup cleanup", err)
	}
	if _, err := acquireOwnerLock(filepath.Join(root, "telemetry")); err == nil {
		t.Fatal("recovery lock released before join")
	}
	close(r.release)
	if err := got.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireOwnerLock(filepath.Join(root, "telemetry"))
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if got.s.Enabled() || got.s.beginJob() {
		t.Fatal("late startup admission")
	}
}
func TestStartInvalidSavedConfigFallsBackAndSafeRecoveryError(t *testing.T) {
	s0 := coreService(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "telemetry"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	cfg.TracesDays = 0
	s, err := startWithRuntime(context.Background(), s0.engine, root, cfg, newManagedRuntime(&policyReader{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if s.Config() != telemetry.DefaultConfig() {
		t.Fatal(s.Config())
	}
	e := s.Status().LastError
	if e == nil || *e != "Could not recover managed telemetry collector: another owner is active or ownership could not be verified" {
		t.Fatal(e)
	}
	if s.Status().CollectorReady {
		t.Fatal("recovery error claimed ready")
	}
}

func TestSourceDismissedSuggestionsAndDailyScheduleSurviveRestart(t *testing.T) {
	base := coreService(t)
	root := t.TempDir()
	s, err := startWithRuntime(context.Background(), base.engine, root, telemetry.DefaultConfig(), startupRuntime(t))
	if err != nil {
		t.Fatal(err)
	}
	suggestions := rank([]telemetry.OperationSummary{{Name: "http.server", Component: "server", Count: 10, P95MS: 200, TotalMS: 3000}}, nil, telemetry.DefaultConfig(), 42)
	id := suggestions[0].ID
	last := int64(42)
	s.mu.Lock()
	s.persisted.Suggestions = suggestions
	s.persisted.LastAnalysisAt = &last
	s.mu.Unlock()
	if err = s.Dismiss(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.persisted.Suggestions = []telemetry.Suggestion{}
	s.mu.Unlock()
	if err = s.savePersisted(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted, err := startWithRuntime(context.Background(), base.engine, root, telemetry.DefaultConfig(), startupRuntime(t))
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close(context.Background())
	if len(restarted.Suggestions()) != 0 {
		t.Fatal(restarted.Suggestions())
	}
	if len(restarted.persisted.DismissedIDs) != 1 || restarted.persisted.DismissedIDs[0] != id {
		t.Fatal(restarted.persisted.DismissedIDs)
	}
	if last := restarted.Status().LastAnalysisAt; last == nil || *last != 42 {
		t.Fatal(last)
	}
}
func TestSourceEnablePersistsStableFirstAnalysisDeadline(t *testing.T) {
	base := coreService(t)
	root := t.TempDir()
	s, err := startWithRuntime(context.Background(), base.engine, root, telemetry.DefaultConfig(), startupRuntime(t))
	if err != nil {
		t.Fatal(err)
	}
	overview, err := s.Overview(context.Background(), 24)
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Operations) != 0 {
		t.Fatal(overview)
	}
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err = s.Configure(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	deadline := *s.Status().NextAnalysisAt
	s.mu.Lock()
	started := *s.persisted.ScheduleStartedAt
	s.mu.Unlock()
	if deadline-started != 3600 {
		t.Fatal("first analysis runs an hour after enabling, not a day", deadline, started)
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	restarted, err := startWithRuntime(context.Background(), base.engine, root, cfg, startupRuntime(t))
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close(context.Background())
	if got := restarted.Status().NextAnalysisAt; got == nil || *got != deadline {
		t.Fatal(got, deadline)
	}
}
