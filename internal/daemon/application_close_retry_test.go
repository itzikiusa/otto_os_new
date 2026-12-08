package daemon

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"otto/internal/events"
	"otto/internal/ownedcommand"
	"otto/internal/plugins/protocol"
	"otto/internal/plugins/supervisor"
	"otto/internal/product"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type appRetryBlenderExecutor struct {
	mu       sync.Mutex
	failure  error
	attempts int
}

func (e *appRetryBlenderExecutor) Run(context.Context, product.BlenderCommand) (product.BlenderOutput, error) {
	return product.BlenderOutput{}, errors.New("native execution forbidden in private app Close fixture")
}
func (e *appRetryBlenderExecutor) Close(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.attempts++
	return e.failure
}
func TestApplicationCloseRetriesOriginalProductBeforeReleasingBorrowers(t *testing.T) {
	f, _, _ := workbenchActualFixture(t)
	owner := &appRetryBlenderExecutor{failure: syscall.EPERM}
	if err := f.app.product.blender.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	retained, err := product.NewBlenderService(product.BlenderOptions{Store: f.store, Repository: f.app.product.repo, Events: f.app.eventBus, DataDir: t.TempDir(), Lifecycle: f.app.ctx, Executor: owner})
	if err != nil {
		t.Fatal(err)
	}
	f.app.product.blender = retained
	var assets, shared atomic.Int32
	oldAssets, oldShared := f.app.closeAssets, f.app.closeEvents
	f.app.closeAssets = func() {
		assets.Add(1)
		if oldAssets != nil {
			oldAssets()
		}
	}
	f.app.closeEvents = func() {
		shared.Add(1)
		if oldShared != nil {
			oldShared()
		}
	}
	f.app.Close()
	owner.mu.Lock()
	attempts := owner.attempts
	owner.mu.Unlock()
	if attempts != 1 || assets.Load() != 0 || shared.Load() != 0 {
		t.Fatal("failed native proof released borrowers", attempts, assets.Load(), shared.Load())
	}
	if err = f.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed store closed", err)
	}
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	if _, err = f.app.eventBus.Publish(events.WorkbenchDocChanged{WorkspaceID: "private", UserID: "private", DocID: "retained"}); err != nil {
		t.Fatal("borrowed bus closed", err)
	}
	w := httptest.NewRecorder()
	f.app.handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/health", nil))
	if w.Code != 503 {
		t.Fatal("failed Close reopened ingress", w.Code)
	}
	if err = f.app.startBackground(context.Background()); err == nil {
		t.Fatal("failed Close allowed background admission")
	}
	owner.mu.Lock()
	owner.failure = nil
	owner.mu.Unlock()
	f.app.Close()
	owner.mu.Lock()
	attempts = owner.attempts
	owner.mu.Unlock()
	if attempts != 2 || assets.Load() != 1 || shared.Load() != 1 {
		t.Fatal("subsequent Close did not retry original owner exactly then release borrowers", attempts, assets.Load(), shared.Load())
	}
	f.app.Close()
	owner.mu.Lock()
	attempts = owner.attempts
	owner.mu.Unlock()
	if attempts != 2 || assets.Load() != 1 || shared.Load() != 1 {
		t.Fatal("completed Close repeated owned cleanup", attempts, assets.Load(), shared.Load())
	}
}

func TestApplicationCloseStateRetainsCursorAndOriginalOwners(t *testing.T) {
	var s applicationCloseState
	var before, native, after, prepare, shared int
	steps := []applicationCloseStep{{"before", func() error { before++; return nil }}, {"native", func() error {
		native++
		if native == 1 {
			return syscall.EPERM
		}
		return nil
	}}, {"borrower", func() error { after++; return nil }}}
	close := func() bool {
		proved := s.closeOwners(func() []applicationCloseStep { prepare++; return steps })
		if proved {
			shared++
		}
		return proved
	}
	if s.run(close) || before != 1 || native != 1 || after != 0 || shared != 0 {
		t.Fatal(before, native, after, shared)
	}
	// Replacing the caller's builder must never replace the retained original.
	steps = nil
	if !s.run(close) || before != 1 || native != 2 || after != 1 || shared != 1 || prepare != 1 {
		t.Fatal(before, native, after, shared, prepare)
	}
	if !s.run(close) || native != 2 || shared != 1 {
		t.Fatal(native, shared)
	}
}
func TestApplicationCloseStateConcurrentCallsJoinOneSuccessfulSequence(t *testing.T) {
	var s applicationCloseState
	var active, max, before, native, after atomic.Int32
	updateMax := func(value int32) {
		for {
			old := max.Load()
			if value <= old || max.CompareAndSwap(old, value) {
				return
			}
		}
	}
	prepare := func() []applicationCloseStep {
		return []applicationCloseStep{{"before", func() error { before.Add(1); return nil }}, {"native", func() error {
			updateMax(active.Add(1))
			defer active.Add(-1)
			if native.Add(1) == 1 {
				return syscall.EPERM
			}
			return nil
		}}, {"after", func() error { after.Add(1); return nil }}}
	}
	stop := func() bool { return s.closeOwners(prepare) }
	start := make(chan struct{})
	var callers sync.WaitGroup
	for i := 0; i < 32; i++ {
		callers.Add(1)
		go func() { defer callers.Done(); <-start; s.run(stop) }()
	}
	close(start)
	callers.Wait()
	if !s.run(stop) || before.Load() != 1 || native.Load() != 2 || after.Load() != 1 || max.Load() != 1 {
		t.Fatal(before.Load(), native.Load(), after.Load(), max.Load())
	}
}

type appRetainedPluginChild struct {
	mu      sync.Mutex
	safe    bool
	retries int
	done    chan struct{}
	once    sync.Once
}

func (c *appRetainedPluginChild) Wait() error {
	<-c.done
	return ownedcommand.OwnershipError{Err: syscall.EPERM}
}
func (c *appRetainedPluginChild) Kill() error { c.once.Do(func() { close(c.done) }); return nil }
func (c *appRetainedPluginChild) Retire(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retries++
	if !c.safe {
		return ownedcommand.OwnershipError{Err: syscall.EPERM}
	}
	return nil
}

type appRetainedPluginLauncher struct {
	child  *appRetainedPluginChild
	starts atomic.Int32
}

func (l *appRetainedPluginLauncher) Start(context.Context, supervisor.Command) (supervisor.Child, error) {
	l.starts.Add(1)
	return l.child, nil
}
func TestApplicationCloseRetriesSamePluginBeforeSharedRuntimeRelease(t *testing.T) {
	f, _, _ := workbenchActualFixture(t)
	ctx := context.Background()
	child := &appRetainedPluginChild{done: make(chan struct{})}
	launcher := &appRetainedPluginLauncher{child: child}
	registry := supervisor.NewSQLiteRegistry(f.store.Reader, f.store.Writer)
	_, err := registry.Upsert(ctx, protocol.Record{Slug: "retained-app-owner", Name: "Private", Source: t.TempDir(), Exec: []string{"must-not-execute"}, Token: "private", InstalledAt: "2026-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := supervisor.New(supervisor.Config{PluginsHome: t.TempDir(), DataDir: t.TempDir(), HostAPI: "http://127.0.0.1:65535/api/v1/plugin-host"}, registry, supervisor.Dependencies{Launcher: launcher, AllocatePort: func() (int, error) { return 22222, nil }, Probe: func(context.Context, string) error { return nil }, Pause: func(context.Context, time.Duration) error { return nil }, Environ: func() []string { return []string{} }, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = owner.Enable(ctx, "retained-app-owner"); err != nil {
		t.Fatal(err)
	}
	f.app.plugins = owner
	var shared atomic.Int32
	original := f.app.stopSessions
	f.app.stopSessions = func() {
		shared.Add(1)
		if original != nil {
			original()
		}
	}
	f.app.Close()
	if shared.Load() != 0 {
		t.Fatal("unproved plugin released shared Manager/runtime")
	}
	if err = f.store.Reader.Ping(); err != nil {
		t.Fatal(err)
	}
	child.mu.Lock()
	attempts := child.retries
	child.safe = true
	child.mu.Unlock()
	if attempts != 1 {
		t.Fatal("first plugin cleanup attempt", attempts)
	}
	f.app.Close()
	child.mu.Lock()
	attempts = child.retries
	child.mu.Unlock()
	if shared.Load() != 1 || attempts != 2 || launcher.starts.Load() != 1 {
		t.Fatal("plugin cleanup did not retry the same original owner before shared release", shared.Load(), attempts, launcher.starts.Load())
	}
	f.app.Close()
	if shared.Load() != 1 {
		t.Fatal("shared runtime closed twice")
	}
}
