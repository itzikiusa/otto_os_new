package supervisor

import (
	"context"
	"errors"
	"os"
	"otto/internal/ownedcommand"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type uncertainPluginChild struct {
	mu      sync.Mutex
	done    chan struct{}
	once    sync.Once
	safe    bool
	retries int
}

func (c *uncertainPluginChild) Wait() error {
	<-c.done
	return ownedcommand.OwnershipError{Err: errors.New("group not proved quiet")}
}
func (c *uncertainPluginChild) Kill() error { c.once.Do(func() { close(c.done) }); return nil }
func (c *uncertainPluginChild) Retire(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.retries++
	if !c.safe {
		return ownedcommand.OwnershipError{Err: errors.New("still unproved")}
	}
	return nil
}

type uncertainPluginLauncher struct {
	child  *uncertainPluginChild
	starts int
}

func (l *uncertainPluginLauncher) Start(context.Context, Command) (Child, error) {
	l.starts++
	return l.child, nil
}
func TestPluginOwnerUnprovedLeaseBlocksRemovalAndReplacement(t *testing.T) {
	m, r, _ := newFixture(t, healthy)
	c := &uncertainPluginChild{done: make(chan struct{})}
	l := &uncertainPluginLauncher{child: c}
	m.deps.Launcher = l
	if _, e := m.Enable(context.Background(), "fixture"); e != nil {
		t.Fatal(e)
	}
	if e := m.Remove(context.Background(), "fixture"); e == nil {
		t.Error("remove discarded an unproved child lease")
	}
	if row, _ := r.Get(context.Background(), "fixture"); row == nil {
		t.Error("registry deleted before child-tree join")
	}
	if _, e := m.Enable(context.Background(), "fixture"); e == nil {
		t.Error("replacement admitted with unproved prior owner")
	}
	if l.starts != 1 {
		t.Errorf("spawned %d children", l.starts)
	}
	c.mu.Lock()
	c.safe = true
	c.mu.Unlock()
	if e := m.Remove(context.Background(), "fixture"); e != nil {
		t.Fatal(e)
	}
	if row, _ := r.Get(context.Background(), "fixture"); row != nil {
		t.Error("joined lease still blocks removal")
	}
}

func TestPluginOwnerSoleWaitFollowsGroupJoinAndCanRetry(t *testing.T) {
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancel()
	var safe atomic.Bool
	var reaped atomic.Int32
	var signals atomic.Int32
	c := &execChild{life: life, cancel: cancel, gate: make(chan struct{}, 1), observe: func() (bool, error) { return true, nil }, quiet: func() (bool, error) { return safe.Load(), nil }, retire: func() error {
		signals.Add(1)
		return ownedcommand.OwnershipError{Err: errors.New("temporary group observation failure")}
	}, soleWait: func() error { reaped.Add(1); return errors.New("exit status") }}
	if e := c.Wait(); !unprovedOwnership(e) {
		t.Fatalf("lost lease: %v", e)
	}
	if reaped.Load() != 0 || c.joined {
		t.Fatal("reaped leader before group join")
	}
	safe.Store(true)
	if e := c.Retire(context.Background()); e != nil {
		t.Fatal(e)
	}
	if reaped.Load() != 1 || !c.joined {
		t.Fatal("retry did not join sole reaper")
	}
	if e := c.Retire(context.Background()); e != nil {
		t.Fatal(e)
	}
	if reaped.Load() != 1 || signals.Load() != 1 {
		t.Fatal("joined owner signaled or reaped twice")
	}
}
func TestPluginOwnerECHILDNeverSignalsOrReaps(t *testing.T) {
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &execChild{life: life, cancel: cancel, gate: make(chan struct{}, 1), observe: func() (bool, error) { return false, syscall.ECHILD }, quiet: func() (bool, error) { t.Error("queried group without child owner"); return true, nil }, retire: func() error { t.Error("signaled stale owner"); return nil }, soleWait: func() error { t.Error("reaped unproved owner"); return nil }}
	if e := c.Wait(); !unprovedOwnership(e) {
		t.Fatalf("lost owner: %v", e)
	}
}

type slowOwnerChild struct {
	uncertainPluginChild
	entered     chan struct{}
	release     chan struct{}
	enteredOnce sync.Once
}

func (c *slowOwnerChild) Retire(context.Context) error {
	c.enteredOnce.Do(func() { close(c.entered) })
	<-c.release
	return nil
}

type singleOwnerLauncher struct{ child Child }

func (l singleOwnerLauncher) Start(context.Context, Command) (Child, error) { return l.child, nil }
func TestPluginOwnerCloseDeadlineRetainsAttemptUntilJoined(t *testing.T) {
	m, _, _ := newFixture(t, healthy)
	c := &slowOwnerChild{uncertainPluginChild: uncertainPluginChild{done: make(chan struct{})}, entered: make(chan struct{}), release: make(chan struct{})}
	m.deps.Launcher = singleOwnerLauncher{c}
	if _, e := m.Enable(context.Background(), "fixture"); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := m.CloseContext(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("close deadline: %v", e)
	}
	<-c.entered
	m.mu.Lock()
	n := len(m.leases)
	attempt := m.closeAttempt
	m.mu.Unlock()
	if n != 1 {
		t.Fatal("deadline forgot lease")
	}
	select {
	case <-attempt.done:
		t.Fatal("cleanup declared done while blocked")
	default:
	}
	if e := m.checkOpen(); e == nil {
		t.Fatal("admitted start after close fence")
	}
	close(c.release)
	if e := m.CloseContext(context.Background()); e != nil {
		t.Fatal(e)
	}
	m.mu.Lock()
	n = len(m.leases)
	m.mu.Unlock()
	if n != 0 {
		t.Fatal("joined lease retained")
	}
}

func TestPluginOwnerUnprovedInstallCannotRotateTokenOrCopy(t *testing.T) {
	m, r, _ := newFixture(t, healthy)
	c := &uncertainPluginChild{done: make(chan struct{})}
	m.deps.Launcher = singleOwnerLauncher{c}
	if _, e := m.Enable(context.Background(), "fixture"); e != nil {
		t.Fatal(e)
	}
	source := t.TempDir()
	if e := os.WriteFile(filepath.Join(source, "otto-plugin.json"), []byte(`{"slug":"fixture","name":"Fixture","exec":["fake-plugin"]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := m.Install(context.Background(), source); e == nil {
		t.Fatal("installed over unproved lease")
	}
	row, _ := r.Get(context.Background(), "fixture")
	if row == nil || row.Token != "secret" {
		t.Fatal("rotated token before retirement")
	}
	if _, e := os.Stat(filepath.Join(m.cfg.PluginsHome, "fixture", "otto-plugin.json")); !os.IsNotExist(e) {
		t.Fatalf("copied source before retirement: %v", e)
	}
	if e := m.Disable(context.Background(), "fixture"); e == nil {
		t.Fatal("disable hid unproved retirement")
	}
	running, cause := m.Runtime("fixture")
	if running || cause == nil {
		t.Fatal("unproved cleanup missing runtime diagnostic")
	}
	c.mu.Lock()
	c.safe = true
	c.mu.Unlock()
	if e := m.CloseContext(context.Background()); e != nil {
		t.Fatal(e)
	}
}
