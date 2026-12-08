package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/k8s"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type cycleFactory func(context.Context, k8s.Cluster) (*k8s.Kubectl, error)

func (f cycleFactory) KubectlFor(ctx context.Context, c k8s.Cluster) (*k8s.Kubectl, error) {
	return f(ctx, c)
}

type cycleSink struct {
	mu      sync.Mutex
	rows    map[string][]string
	queries []string
	fail    map[string]error
}

func (s *cycleSink) Available() bool                    { return true }
func (s *cycleSink) Exec(context.Context, string) error { return errors.New("unexpected cycle DDL") }
func (s *cycleSink) InsertNDJSON(ctx context.Context, table, body string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[table] = append(s.rows[table], body)
	return s.fail[table]
}
func (s *cycleSink) QueryRows(ctx context.Context, q string) ([]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, q)
	return []any{}, nil
}
func TestPrivateCollectorKubectlProcess(t *testing.T) {
	if os.Getenv("OTTO_COLLECTOR_FIXTURE") != "1" {
		return
	}
	args := []string{}
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(91)
	}
	if args[0] == "proxy" {
		fmt.Fprintln(os.Stderr, "private proxy unavailable")
		os.Exit(1)
	}
	if len(args) > 1 && args[0] == "get" && args[1] == "pods" {
		ns := ""
		for i, a := range args {
			if a == "-n" && i+1 < len(args) {
				ns = args[i+1]
			}
		}
		if ns == os.Getenv("OTTO_COLLECTOR_FAIL_NS") {
			fmt.Fprintln(os.Stderr, "Error from server (Forbidden): private sweep denied")
			os.Exit(1)
		}
		fmt.Printf(`{"items":[{"metadata":{"name":"api-abcdef1234-abcd1","namespace":%q,"creationTimestamp":"2026-01-01T00:00:00Z","ownerReferences":[{"kind":"ReplicaSet","name":"api-abcdef1234","controller":true}]},"spec":{"containers":[{"name":"main","ports":[{"containerPort":9000}],"resources":{"limits":{"memory":"128Mi"},"requests":{"cpu":"100m"}}}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"main","restartCount":0}]}}]}`, ns)
		os.Exit(0)
	}
	if len(args) > 1 && args[0] == "get" && args[1] == "events" {
		fmt.Print(`{"items":[{"reason":"BackOff","lastTimestamp":"2030-01-02T12:00:00Z","metadata":{"namespace":"shop"},"involvedObject":{"kind":"Pod","name":"api-abcdef1234-abcd1"}}]}`)
		os.Exit(0)
	}
	if len(args) > 2 && args[0] == "get" && args[1] == "--raw" {
		path := args[2]
		switch {
		case strings.Contains(path, "metrics.k8s.io"):
			fmt.Print(`{"items":[{"metadata":{"name":"api-abcdef1234-abcd1","namespace":"shop"},"containers":[{"name":"main","usage":{"cpu":"100m","memory":"64Mi"}}]}]}`)
		case strings.HasSuffix(path, "/info"):
			fmt.Print(`{"version":"v1"}`)
		case strings.HasSuffix(path, "/metrics"):
			fmt.Printf("http_requests_total{code=\"200\"} %s\n", os.Getenv("OTTO_COLLECTOR_COUNTER"))
		case strings.HasSuffix(path, "/missing"):
			fmt.Fprintln(os.Stderr, "Error from server (NotFound): app missing")
			os.Exit(1)
		default:
			fmt.Fprintln(os.Stderr, "unexpected private raw path")
			os.Exit(92)
		}
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "unexpected private argv")
	os.Exit(93)
}
func cycleFixture(t *testing.T) (*Collector, *cycleSink, k8s.Cluster, Config, *[]string) {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	bus, e := events.NewBus(events.DefaultCapacity)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	env := []string{"OTTO_COLLECTOR_FIXTURE=1", "OTTO_COLLECTOR_COUNTER=100", "GORACE=atexit_sleep_ms=0"}
	sink := &cycleSink{rows: map[string][]string{}, fail: map[string]error{}}
	factory := cycleFactory(func(context.Context, k8s.Cluster) (*k8s.Kubectl, error) {
		args := []string{"-test.run=^TestPrivateCollectorKubectlProcess$", "--"}
		return &k8s.Kubectl{Program: exe, Base: args, BaseStream: args, Executor: k8s.OSExecutor{Environment: env}}, nil
	})
	now := classifyNow(t)
	collector, e := NewCollector(CollectorOptions{Store: store, Factory: factory, Sink: sink, Events: bus, Cache: NewDashboardCache(), Counters: NewCounterState(), Latest: NewLatestSnapshots(), ProxyOptions: k8s.ProxyOptions{TempDir: t.TempDir(), Environment: env}, Now: func() chronotime.Time { return now }})
	if e != nil {
		t.Fatal(e)
	}
	cfg := DefaultConfig()
	cfg.Namespaces = []string{"shop"}
	cfg.Transport = Proxy
	cfg.Probes = []Probe{{Name: "info", Path: "/info", Format: JSON, TimeoutMS: 3000, Mappings: []Mapping{{Field: "version", Label: ptr("version"), Unit: Number}}}, {Name: "metrics", Path: "/metrics", Format: Prometheus, TimeoutMS: 3000}, {Name: "health", Path: "/missing", Format: Health, TimeoutMS: 3000}}
	return collector, sink, k8s.Cluster{ID: "c1", Name: "test"}, cfg, &env
}
func TestSourceMonitorCyclePrivateCLIStatusWideVersionsAndPersistence(t *testing.T) {
	c, sink, cluster, cfg, env := cycleFixture(t)
	state := NewLoopState(k8s.ForwardOptions{Environment: *env})
	defer state.Close()
	out := c.RunCycleWith(context.Background(), cluster, cfg, Snapshot{}, nil, state)
	if out.Unreachable || out.Snapshot == nil || out.Status.PodsSeen != 1 || out.Status.PodsScraped != 1 || out.Status.PodsFailed != 0 || out.Status.MetricsServer != "ok" || out.Status.TransportUsed != "proxy" || out.Status.LastOKAt == nil || out.Status.LastError != "1 parse error(s)" || out.SamplesWritten != 11 || out.EventsWritten != 1 {
		t.Fatal(out)
	}
	key := "shop/api-abcdef1234-abcd1"
	if (*out.Snapshot)[key].Version != "v1" {
		t.Fatal(out.Snapshot)
	}
	var wide map[string]any
	json.Unmarshal([]byte(sink.rows[PodCycleTable][0]), &wide)
	if wide["req"] != float64(0) || wide["mem"] != float64(64*1024*1024) {
		t.Fatal(wide)
	}
	*env = []string{"OTTO_COLLECTOR_FIXTURE=1", "OTTO_COLLECTOR_COUNTER=120", "GORACE=atexit_sleep_ms=0"}
	previousAt := classifyNow(t)
	next := c.RunCycleWith(context.Background(), cluster, cfg, *out.Snapshot, &previousAt, state)
	if next.SamplesWritten != 5 || len(sink.queries) != 1 {
		t.Fatal(next, len(sink.queries))
	}
	json.Unmarshal([]byte(sink.rows[PodCycleTable][1]), &wide)
	if wide["req"] != float64(20) {
		t.Fatal(wide)
	}
}
func TestSourceMonitorCycleWritesAllAndLastErrorPrecedence(t *testing.T) {
	c, sink, cluster, cfg, _ := cycleFixture(t)
	sink.fail["k8s_samples"] = errors.New("sample write")
	sink.fail[PodCycleTable] = errors.New("wide write")
	sink.fail["k8s_events"] = errors.New("event write")
	before := c.cache.Generation()
	out := c.RunCycle(context.Background(), cluster, cfg, Snapshot{}, nil)
	if out.Unreachable || out.Status.LastOKAt != nil || out.Status.LastError != "write events: event write" || out.Snapshot == nil || len(sink.rows) != 3 || c.cache.Generation() != before+1 {
		t.Fatal(out, sink.rows, c.cache.Generation())
	}
}
func TestSourceMonitorCycleFactoryAndOrderedSweepFailures(t *testing.T) {
	c, sink, cluster, cfg, env := cycleFixture(t)
	*env = append(*env, "OTTO_COLLECTOR_FAIL_NS=bad")
	cfg.Namespaces = []string{"shop", "bad"}
	out := c.RunCycle(context.Background(), cluster, cfg, Snapshot{}, nil)
	if !out.Unreachable || out.Snapshot != nil || !strings.HasPrefix(out.Status.LastError, "list pods in bad:") || out.SamplesWritten != 0 || len(sink.rows) != 0 {
		t.Fatal(out, sink.rows)
	}
	c.factory = cycleFactory(func(context.Context, k8s.Cluster) (*k8s.Kubectl, error) {
		return nil, errors.New("credentials unavailable")
	})
	out = c.RunCycle(context.Background(), cluster, cfg, Snapshot{}, nil)
	if !out.Unreachable || out.Status.LastError != "credentials unavailable" || out.Snapshot != nil {
		t.Fatal(out)
	}
}
