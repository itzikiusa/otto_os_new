package monitor

import (
	"context"
	"errors"
	"otto/internal/events"
	"otto/internal/k8s"
	"strings"
	"sync"
	"testing"
	"time"
)

type loopSink struct {
	*cycleSink
	available bool
	execs     []string
	execError error
}

func (s *loopSink) Available() bool { return s.available }
func (s *loopSink) Exec(ctx context.Context, q string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.execs = append(s.execs, q)
	if s.execError != nil {
		return s.execError
	}
	return nil
}
func (s *loopSink) QueryRows(ctx context.Context, q string) ([]any, error) {
	if strings.Contains(q, "system.tables") {
		out := []any{}
		for _, v := range Views() {
			out = append(out, map[string]any{"name": v})
		}
		return out, nil
	}
	if strings.Contains(q, "data_skipping_indices") {
		out := []any{}
		for _, v := range WideTables() {
			out = append(out, map[string]any{"name": v})
		}
		return out, nil
	}
	return s.cycleSink.QueryRows(ctx, q)
}
func enableLoopFixture(t *testing.T, c *Collector, cfg Config) {
	t.Helper()
	ctx := context.Background()
	_, e := k8s.NewClustersRepo(c.store).Create(ctx, k8s.NewCluster{ID: "c1", Name: "test", Source: k8s.Imported, ContextName: "ctx"})
	if e != nil {
		t.Fatal(e)
	}
	cfg.Enabled = true
	if _, e = k8s.NewMonitorRepo(c.store).UpsertConfig(ctx, ToRow("c1", cfg)); e != nil {
		t.Fatal(e)
	}
}
func TestSourceMonitorLoopActualConfigSchemaStatusAndEvent(t *testing.T) {
	c, raw, _, cfg, _ := cycleFixture(t)
	enableLoopFixture(t, c, cfg)
	sink := &loopSink{cycleSink: raw, available: true}
	c.sink = sink
	c.schema = NewSchemaService(sink, SchemaOptions{})
	sub := c.events.Subscribe()
	defer sub.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var sleeps []time.Duration
	c.sleep = func(ctx context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		cancel()
		return context.Canceled
	}
	c.RunLoop(ctx, "c1")
	row, e := k8s.NewMonitorRepo(c.store).GetStatus(context.Background(), "c1")
	if e != nil || row == nil || row.LastOKAt == nil || len(ParseSnapshot(string(row.Snapshot))) != 1 {
		t.Fatal(row, e)
	}
	if len(sink.execs) != 4 || sink.execs[0] != SchemaSQL(cfg.RetentionDays) || sink.execs[1] != WideSchemaSQL(cfg.RetentionDays) || sink.execs[2] != WideViewsSQL() || sink.execs[3] != AlterTTLSQL(cfg.RetentionDays) {
		t.Fatal(sink.execs)
	}
	if len(sleeps) != 1 || sleeps[0] < 0 || sleeps[0] > time.Duration(cfg.IntervalSecs)*time.Second {
		t.Fatal(sleeps)
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	cycle, ok := event.(*events.K8sMonitorCycle)
	if !ok {
		v, yes := event.(events.K8sMonitorCycle)
		if !yes {
			t.Fatal(event)
		}
		cycle = &v
	}
	if !cycle.Ok || cycle.PodsScraped != 1 || cycle.ClusterID != "c1" {
		t.Fatal(cycle)
	}
	if c.latest.Get("c1", row.LastCycleAt) == nil {
		t.Fatal("persisted latest not published")
	}
}
func TestSourceMonitorLoopUnavailableAndSchemaBackoff(t *testing.T) {
	for _, unavailable := range []bool{true, false} {
		t.Run(map[bool]string{true: "offline", false: "schema"}[unavailable], func(t *testing.T) {
			c, raw, _, cfg, _ := cycleFixture(t)
			enableLoopFixture(t, c, cfg)
			sink := &loopSink{cycleSink: raw, available: !unavailable, execError: errors.New("private DDL failed")}
			c.sink = sink
			c.schema = NewSchemaService(sink, SchemaOptions{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var waits []time.Duration
			c.sleep = func(ctx context.Context, d time.Duration) error {
				waits = append(waits, d)
				if len(waits) == 2 {
					cancel()
					return context.Canceled
				}
				return nil
			}
			c.RunLoop(ctx, "c1")
			row, e := k8s.NewMonitorRepo(c.store).GetStatus(context.Background(), "c1")
			if e != nil || row == nil {
				t.Fatal(row, e)
			}
			base := time.Duration(cfg.IntervalSecs) * time.Second
			if unavailable {
				if row.LastError != "usage engine (ClickHouse) is not available" || len(sink.execs) != 0 || len(waits) != 2 || waits[0] != base || waits[1] != base {
					t.Fatal(row, waits, sink.execs)
				}
			} else {
				if row.LastError != "monitor storage initialization failed: private DDL failed" || len(waits) != 2 || waits[0] != 2*base || waits[1] != 4*base {
					t.Fatal(row, waits)
				}
			}
			if len(raw.rows) != 0 {
				t.Fatal("cycle ran before actual storage readiness")
			}
		})
	}
}
func TestSourceMonitorLoopStopsWhenDisabledOrMissing(t *testing.T) {
	c, _, _, cfg, _ := cycleFixture(t)
	enableLoopFixture(t, c, cfg)
	cfg.Enabled = false
	k8s.NewMonitorRepo(c.store).UpsertConfig(context.Background(), ToRow("c1", cfg))
	var mu sync.Mutex
	calls := 0
	c.factory = cycleFactory(func(context.Context, k8s.Cluster) (*k8s.Kubectl, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, errors.New("must not launch")
	})
	c.sleep = func(context.Context, time.Duration) error { t.Fatal("disabled loop slept"); return nil }
	c.RunLoop(context.Background(), "c1")
	c.RunLoop(context.Background(), "missing")
	if calls != 0 {
		t.Fatal(calls)
	}
}

func TestSourceMonitorLoopCancellationAbortsBeforeStatusAndBroadcast(t *testing.T) {
	c, raw, _, cfg, _ := cycleFixture(t)
	enableLoopFixture(t, c, cfg)
	sink := &loopSink{cycleSink: raw, available: true}
	c.sink = sink
	c.schema = NewSchemaService(sink, SchemaOptions{})
	entered := make(chan struct{})
	c.factory = cycleFactory(func(ctx context.Context, _ k8s.Cluster) (*k8s.Kubectl, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	sub := c.events.Subscribe()
	defer sub.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { c.RunLoop(ctx, "c1"); close(done) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("private factory not entered")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("loop cancellation did not join")
	}
	if event, e := sub.TryRecv(); e == nil {
		t.Fatal("source aborted task cannot publish completed cycle", event)
	}
	status, e := k8s.NewMonitorRepo(c.store).GetStatus(context.Background(), "c1")
	if e != nil || status != nil {
		t.Fatal(status, e)
	}
}
