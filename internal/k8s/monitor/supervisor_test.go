package monitor

import (
	"context"
	"os"
	"os/exec"
	"otto/internal/events"
	"otto/internal/k8s"
	"otto/internal/state"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceMonitorSupervisorReconcile(t *testing.T) {
	plan := ReconcileCollectors(map[string]string{"a": "t1", "b": "t1"}, []EnabledCollector{{"a", "t2"}, {"c", "t1"}})
	if !reflect.DeepEqual(plan.Stop, []string{"a", "b"}) || !reflect.DeepEqual(plan.Start, []EnabledCollector{{"a", "t2"}, {"c", "t1"}}) {
		t.Fatal(plan)
	}
	same := ReconcileCollectors(map[string]string{"a": "t1"}, []EnabledCollector{{"a", "t1"}})
	if len(same.Stop) != 0 || len(same.Start) != 0 {
		t.Fatal(same)
	}
	if MonitorScanInterval != 15*time.Second {
		t.Fatal(MonitorScanInterval)
	}
}

type loopRunnerFunc func(context.Context, string)

func (f loopRunnerFunc) RunLoop(ctx context.Context, id string) { f(ctx, id) }
func TestSourceMonitorSupervisorActualStoreConfigRestartDisableAndJoin(t *testing.T) {
	c, _, _, cfg, _ := cycleFixture(t)
	enableLoopFixture(t, c, cfg)
	started := make(chan string, 8)
	stopped := make(chan string, 8)
	runner := loopRunnerFunc(func(ctx context.Context, id string) { started <- id; <-ctx.Done(); stopped <- id })
	scheduler, e := startSupervisor(context.Background(), SupervisorOptions{Repo: k8s.NewMonitorRepo(c.store), Events: c.events, Runner: runner}, 10*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer scheduler.Close()
	wait := func(ch <-chan string, want string) {
		t.Helper()
		select {
		case got := <-ch:
			if got != want {
				t.Fatal(got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("supervisor transition timeout", want)
		}
	}
	wait(started, "c1")
	if _, e = c.store.Writer.ExecContext(context.Background(), "UPDATE k8s_monitor_configs SET updated_at=? WHERE cluster_id=?", "changed", "c1"); e != nil {
		t.Fatal(e)
	}
	wait(stopped, "c1")
	wait(started, "c1")
	if _, e = c.store.Writer.ExecContext(context.Background(), "UPDATE k8s_monitor_configs SET enabled=0 WHERE cluster_id=?", "c1"); e != nil {
		t.Fatal(e)
	}
	wait(stopped, "c1")
	scheduler.Close()
}
func TestSourceMonitorSupervisorClusterDeletionImmediateAndBusClosure(t *testing.T) {
	c, _, _, cfg, _ := cycleFixture(t)
	enableLoopFixture(t, c, cfg)
	started, stopped := make(chan string, 1), make(chan string, 1)
	runner := loopRunnerFunc(func(ctx context.Context, id string) { started <- id; <-ctx.Done(); stopped <- id })
	scheduler, e := startSupervisor(context.Background(), SupervisorOptions{Repo: k8s.NewMonitorRepo(c.store), Events: c.events, Runner: runner}, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	defer scheduler.Close()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("not started")
	}
	c.events.Publish(events.K8sClusterUpdated{ClusterID: "c1", Deleted: true})
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("deletion waited for scan")
	}
	c.events.Close()
	scheduler.Close() // Closed event bus must park on timer/cancel, never spin.
}
func TestSourceMonitorSupervisorCloseJoinsActiveCollector(t *testing.T) {
	c, _, _, cfg, _ := cycleFixture(t)
	enableLoopFixture(t, c, cfg)
	entered, exited := make(chan struct{}), make(chan struct{})
	runner := loopRunnerFunc(func(ctx context.Context, id string) { close(entered); <-ctx.Done(); close(exited) })
	scheduler, e := StartSupervisor(context.Background(), SupervisorOptions{Repo: k8s.NewMonitorRepo(c.store), Events: c.events, Runner: runner})
	if e != nil {
		t.Fatal(e)
	}
	defer scheduler.Close()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("not started")
	}
	scheduler.Close()
	select {
	case <-exited:
	default:
		t.Fatal("close returned without child join")
	}
}

func TestPrivateMonitorSupervisorPanicIsolation(t *testing.T) {
	if os.Getenv("OTTO_SUPERVISOR_PANIC_FIXTURE") != "1" {
		return
	}
	root := os.Getenv("OTTO_SUPERVISOR_PANIC_ROOT")
	store, e := state.Open(context.Background(), filepath.Join(root, "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	bus, e := events.NewBus(events.DefaultCapacity)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	_, e = k8s.NewClustersRepo(store).Create(context.Background(), k8s.NewCluster{ID: "c1", Name: "test", Source: k8s.Imported, ContextName: "ctx"})
	if e != nil {
		t.Fatal(e)
	}
	cfg := DefaultConfig()
	cfg.Enabled = true
	if _, e = k8s.NewMonitorRepo(store).UpsertConfig(context.Background(), ToRow("c1", cfg)); e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	proof := make(chan struct{})
	runner := loopRunnerFunc(func(ctx context.Context, id string) {
		if calls.Add(1) == 1 {
			panic("private collector panic")
		}
		if e := os.WriteFile(filepath.Join(root, "restarted"), []byte("owned"), 0600); e != nil {
			panic(e)
		}
		close(proof)
		<-ctx.Done()
	})
	scheduler, e := startSupervisor(context.Background(), SupervisorOptions{Repo: k8s.NewMonitorRepo(store), Events: bus, Runner: runner}, time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	defer scheduler.Close()
	select {
	case <-proof:
	case <-time.After(2 * time.Second):
		t.Fatal("panicked task not restarted")
	}
	scheduler.Close()
}
func TestSourceMonitorSupervisorPanickedTaskDoesNotKillDaemon(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPrivateMonitorSupervisorPanicIsolation$")
	cmd.Env = []string{"OTTO_SUPERVISOR_PANIC_FIXTURE=1", "OTTO_SUPERVISOR_PANIC_ROOT=" + root, "GORACE=atexit_sleep_ms=0"}
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("source Tokio task panic must leave supervisor alive: %v\n%s", e, out)
	}
	if _, e = os.Stat(filepath.Join(root, "restarted")); e != nil {
		t.Fatal(e)
	}
}
