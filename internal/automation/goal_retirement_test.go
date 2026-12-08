package automation

import (
	"context"
	"errors"
	"otto/internal/agentrun"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The outer controller can leave owned/registry while its deadline-bounded
// worker still holds borrowed services. Neither row status nor ActiveLoops
// proves that work retired.
func TestGoalWaitRetiredJoinsLateBudgetGeneration(t *testing.T) {
	s, _, _, loop := goalServiceFixture(t)
	h := NewGoalControl()
	s.mu.Lock()
	s.trackGoalLocked(loop.ID, h)
	s.workers.Add(1)
	s.mu.Unlock()
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	entered := make(chan struct{})
	result := withinGoalBudget(context.Background(), &s.workers, s.registry(), h, 10*time.Millisecond, 10*time.Millisecond, func(context.Context) { close(entered); <-release })
	<-entered
	if !result.Expired {
		t.Fatal(result)
	}
	s.finishGoalWorker(h) // outer controller actually returned
	if s.ActiveLoops() != 0 {
		t.Fatal("synthetic outer controller remains active")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := s.WaitRetired(ctx, loop.ID); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("late budget work not joined: %v", e)
	}
	if s.Retired(loop.ID) {
		t.Fatal("outstanding budget generation reported retired")
	}
	if !s.Retired("unrelated") {
		t.Fatal("unrelated ID blocked by another generation")
	}
	if h.Cancel.Load() {
		t.Fatal("passive join canceled the controller")
	}
	if e := s.WaitRetired(context.Background(), "unrelated"); e != nil {
		t.Fatal(e)
	}
	unblock()
	must(t, s.WaitRetired(context.Background(), loop.ID))
	if !s.Retired(loop.ID) {
		t.Fatal("joined generation not retired")
	}
	s.mu.Lock()
	n := len(s.retiring)
	s.mu.Unlock()
	if n != 0 {
		t.Fatal("completed generation retained", n)
	}
}

func TestGoalWaitRetiredIncludesReplacementAndDoesNotCancelEither(t *testing.T) {
	s, _, _, loop := goalServiceFixture(t)
	first, second := NewGoalControl(), NewGoalControl()
	s.mu.Lock()
	s.trackGoalLocked(loop.ID, first)
	s.workers.Add(1)
	s.trackGoalLocked(loop.ID, second)
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.finishGoalWorker(second)
	if s.Retired(loop.ID) {
		t.Fatal("replacement generation absent from snapshot")
	}
	s.finishGoalWorker(first)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := s.WaitRetired(ctx, loop.ID); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if first.Cancel.Load() || second.Cancel.Load() {
		t.Fatal("join changed generation policy")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	if e := s.WaitRetired(ctx2, loop.ID); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("replacement ignored", e)
	}
}

// Create deliberately ignores attempt cancellation. This real manager hook
// holds startup before PTY creation, then panics into the executor's existing
// startup recovery: no native CLI or shell is executed by this fixture.
func TestGoalWaitRetiredJoinsActualLateExecutorStartup(t *testing.T) {
	s, repo, _, loop := goalServiceFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	home := t.TempDir()
	registry := meta.NewRegistry(map[string]any{"private-retirement": map[string]any{"cmd": filepath.Join(home, "never-installed")}}, meta.Host{LookupEnv: func(k string) (string, bool) { return home, k == "HOME" }, ResolvesOnPath: func(string) bool { return true }})
	manager := sessionmanager.New(sessionsrepo.New(repo.store), s.o.Events, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir(), Isolated: true, PreSpawnHook: sessionmanager.PreSpawnHookFunc(func(context.Context, workspaces.Workspace, string, string, *sessionmanager.SpawnContext) (sessionmanager.Injection, error) {
		close(entered)
		<-release
		panic("private pre-spawn rejection; no child")
	})})
	t.Cleanup(func() { _, _, e := manager.ShutdownForRestart(context.Background()); must(t, e) })
	s.o.Roles.o.Manager = manager
	h := NewGoalControl()
	s.mu.Lock()
	s.trackGoalLocked(loop.ID, h)
	s.workers.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan agentrun.RunOutcome, 1)
	go func() {
		defer s.finishGoalWorker(h)
		done <- s.executorAttempt(ctx, loop, "unused-private-iteration", 1, 0, GoalLoopAgentCfg{Name: "private", Provider: "private-retirement"}, t.TempDir(), "private", filepath.Join(t.TempDir(), "unused-output"), h)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual manager did not reach private pre-spawn barrier")
	}
	cancel()
	select {
	case out := <-done:
		if out.Reason != agentrun.Stopped {
			t.Fatal(out)
		}
	case <-time.After(time.Second):
		t.Fatal("attempt did not honor cancellation boundary")
	}
	wait, cancelWait := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelWait()
	if e := s.WaitRetired(wait, loop.ID); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("late executor startup escaped per-ID join", e)
	}
	unblock()
	joined, cancelJoin := context.WithTimeout(context.Background(), time.Second)
	defer cancelJoin()
	must(t, s.WaitRetired(joined, loop.ID))
	if manager.LiveCount() != 0 {
		t.Fatal("private barrier unexpectedly created a child")
	}
}
