package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/activitymodel"
	"otto/internal/events"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/usage/budget"
	"otto/internal/usage/sampler"
	"otto/internal/usage/tailer"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clockRequest struct {
	seconds uint64
	release chan struct{}
}
type runtimeClockFixture struct{ requests chan clockRequest }

func (c *runtimeClockFixture) Wait(ctx context.Context, seconds uint64) bool {
	r := clockRequest{seconds, make(chan struct{})}
	select {
	case c.requests <- r:
	case <-ctx.Done():
		return false
	}
	select {
	case <-r.release:
		return true
	case <-ctx.Done():
		return false
	}
}
func nextClock(t *testing.T, c *runtimeClockFixture, seconds uint64) clockRequest {
	t.Helper()
	select {
	case request := <-c.requests:
		if request.seconds != seconds {
			t.Fatal(request.seconds, seconds)
		}
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("runtime clock not reached")
		return clockRequest{}
	}
}
func runtimeManager(t *testing.T, repo *sessionsrepo.Repo, bus *events.Bus) *sessionmanager.Manager {
	t.Helper()
	return sessionmanager.New(repo, bus, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true})
}
func runtimeWatchFactory(callback func(tailer.WatchBatch)) (tailer.WatchStream, error) {
	return &hostWatch{closed: make(chan struct{}), callback: callback}, nil
}
func TestSourceRuntimeRecorderProviderCacheEvictionAndRetry(t *testing.T) {
	ctx := context.Background()
	repo, store := hostSessions(t)
	session, err := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "usage-workspace", CreatedBy: "usage-owner", Kind: sessionmodel.Agent, Provider: "claude", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var rows []Event
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events FORMAT") {
			for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
				var row Event
				if err := json.Unmarshal([]byte(line), &row); err != nil {
					t.Error(err)
				}
				mu.Lock()
				rows = append(rows, row)
				mu.Unlock()
			}
		}
	}))
	defer server.Close()
	e := StartEngine(ctx, DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "private", nil }, ClickHouse: ClickHouseOptions{Starter: &fixtureStarter{url: server.URL}}})
	defer e.Close()
	if err = e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	gate, err := budget.New(store, e)
	if err != nil {
		t.Fatal(err)
	}
	bus, _ := events.NewBus(128)
	defer bus.Close()
	clock := &runtimeClockFixture{make(chan clockRequest)}
	manager := runtimeManager(t, repo, bus)
	runtime, err := StartRuntime(ctx, RuntimeOptions{Engine: e, Sessions: repo, Manager: manager, Events: bus, Budgets: gate, Tailer: TailerOptions{Home: t.TempDir(), WatchFactory: runtimeWatchFactory}, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	nextClock(t, clock, 3)
	if _, err = StartRuntime(ctx, RuntimeOptions{Engine: e, Sessions: repo, Manager: manager, Events: bus, Budgets: gate, Tailer: TailerOptions{Home: t.TempDir()}, Clock: clock}); err == nil {
		t.Fatal("duplicate recorder runtime accepted")
	}
	detail := json.RawMessage(`{"model":"claude-opus-4-1","cost_usd":1,"usage":{"input_tokens":11,"output_tokens":22}}`)
	publish := func(id string, kind activitymodel.TrailKind) {
		_, err := bus.Publish(events.TrailAppended{WorkspaceID: "usage-workspace", SessionID: id, Event: activitymodel.TrailEvent{Kind: kind, Detail: &detail}})
		if err != nil {
			t.Fatal(err)
		}
	}
	publish(session.ID, activitymodel.TrailKindNote)
	publish(session.ID, activitymodel.TrailKindTool)
	eventuallyUsage(t, func() bool { return e.UsageGeneration() == 1 })
	if err = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE sessions SET provider='codex' WHERE id=?", session.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	publish(session.ID, activitymodel.TrailKindCommand)
	eventuallyUsage(t, func() bool { return e.UsageGeneration() == 2 })
	bus.Publish(events.SessionStatus{SessionID: session.ID, Status: sessionmodel.Exited})
	publish(session.ID, activitymodel.TrailKindWeb)
	eventuallyUsage(t, func() bool { return e.UsageGeneration() == 3 })
	publish("late-visible", activitymodel.TrailKindFile)
	eventuallyUsage(t, func() bool { return e.UsageGeneration() == 4 })
	if err = store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('late-visible','usage-workspace','agent','grok','late','running','/private','usage-owner','2026-01-01T00:00:00+00:00','2026-01-01T00:00:00+00:00','{}')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	publish("late-visible", activitymodel.TrailKindSkill)
	eventuallyUsage(t, func() bool { return e.UsageGeneration() == 5 })
	if !e.FlushLegacy(ctx, true) {
		t.Fatal("recorded trail rows did not flush")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"claude", "claude", "codex", "", "grok"}
	if len(rows) != len(want) {
		t.Fatal(rows)
	}
	for i, row := range rows {
		if row.Provider != want[i] || row.InputTokens != 11 || row.OutputTokens != 22 || row.CostUSD != 1 || row.TS == nil || row.Origin != "" {
			t.Fatal(i, row)
		}
	}
	if err = runtime.Close(); err != nil || e.Available() {
		t.Fatal(err, e.Available())
	}
}

type runtimeSampleReader struct{ cpu, process atomic.Int32 }

func (r *runtimeSampleReader) Clock() (sampler.Clock, error) {
	return sampler.Clock{TicksPerSecond: 100, TimebaseNumer: 1, TimebaseDenom: 1, CPUs: []sampler.CPUTicks{{User: 10, Idle: 10}}}, nil
}
func (r *runtimeSampleReader) CPUs() ([]sampler.CPUTicks, error) {
	n := r.cpu.Add(10)
	return []sampler.CPUTicks{{User: 10 + n, Idle: 10 + n}}, nil
}
func (r *runtimeSampleReader) Memory() (sampler.Memory, error) {
	return sampler.Memory{TotalBytes: 1024 * 1048576, PageSize: 4096, InternalPages: 100, PurgeablePages: 10, WiredPages: 20, CompressedPages: 5}, nil
}
func (r *runtimeSampleReader) Process() (sampler.Process, error) {
	n := r.process.Add(1)
	return sampler.Process{Present: true, ResidentBytes: 4 * 1048576, TotalUser: uint64(n) * 100000000}, nil
}
func (r *runtimeSampleReader) LoadAverage() (float64, error) { return 1.5, nil }
func (r *runtimeSampleReader) Hostname() (string, error)     { return "private-fixture", nil }
func TestSourceRuntimeSamplerPersistentInterestParkAndJoin(t *testing.T) {
	ctx := context.Background()
	repo, store := hostSessions(t)
	bus, _ := events.NewBus(128)
	defer bus.Close()
	observer := bus.Subscribe()
	defer observer.Close()
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.Copy(io.Discard, r.Body) }))
	var now atomic.Int64
	now.Store(time.Now().Unix())
	e := StartEngine(ctx, DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "private", nil }, ClickHouse: ClickHouseOptions{Starter: &fixtureStarter{url: ch.endpoint}}, Now: func() time.Time { return time.Unix(now.Load(), 0) }})
	defer e.Close()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	waitMaintenanceFixture(t, e)
	gate, _ := budget.New(store, e)
	clock := &runtimeClockFixture{make(chan clockRequest)}
	reader := &runtimeSampleReader{}
	var factories atomic.Int32
	factory := func() (RuntimeSampler, error) {
		factories.Add(1)
		at := time.Unix(0, 0)
		native, err := sampler.NewWithReader(reader, sampler.Options{Now: func() time.Time { return at }, Sleep: func(d time.Duration) { at = at.Add(d) }})
		return &MetricsSampler{native: native}, err
	}
	runtime, err := StartRuntime(ctx, RuntimeOptions{Engine: e, Sessions: repo, Manager: runtimeManager(t, repo, bus), Events: bus, Budgets: gate, Tailer: TailerOptions{Home: t.TempDir(), WatchFactory: runtimeWatchFactory}, Clock: clock, SamplerFactory: factory})
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	first := nextClock(t, clock, 3)
	if factories.Load() != 0 {
		t.Fatal("sampler constructed before initial delay")
	}
	e.Record(Event{WorkspaceID: "usage-workspace", SessionID: "recent", Provider: "claude", Kind: "tool"})
	e.SetMetricsInterval(0)
	close(first.release)
	next := nextClock(t, clock, 5)
	if factories.Load() != 1 || reader.process.Load() != 1 {
		t.Fatal(factories.Load(), reader.process.Load())
	}
	metrics, err := e.Metrics(ctx, 60)
	if err != nil || len(metrics) != 1 || metrics[0].CPUPct != 50 || metrics[0].ProcessRSSMB != 4 || metrics[0].LoadAvg1 != 1.5 || metrics[0].ActiveSessions != 0 {
		t.Fatal(metrics, err)
	}
	ticks := 0
	for {
		event, err := observer.TryRecv()
		if err != nil {
			break
		}
		if event.TypeName() == "usage_metrics_tick" {
			ticks++
		}
	}
	if ticks != 1 {
		t.Fatal("missing real sampling tick", ticks)
	}
	if parked, err := e.ClickHouse().MaybePark(ctx, 0); err != nil || !parked {
		t.Fatal(parked, err)
	}
	now.Add(601)
	close(next.release)
	nextClock(t, clock, 5)
	if reader.process.Load() != 1 || !e.ClickHouse().Parked() {
		t.Fatal("idle sampler collected/woke parked engine", reader.process.Load())
	}
	if err = runtime.Close(); err != nil || e.Available() {
		t.Fatal(err, e.Available())
	}
}

func TestSourceRuntimeBudgetTicksRetryWithoutStampRecoverAndDedupe(t *testing.T) {
	ctx := context.Background()
	repo, store := hostSessions(t)
	bus, _ := events.NewBus(128)
	defer bus.Close()
	observer := bus.Subscribe()
	defer observer.Close()
	var scans atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "GROUP BY session_id") {
			scans.Add(1)
			io.WriteString(w, strings.ReplaceAll(reportSessionRow, `"cost_usd":0.123457`, `"cost_usd":1`)+"\n")
		}
	}))
	defer server.Close()
	e := StartEngine(ctx, DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "private", nil }, ClickHouse: ClickHouseOptions{Starter: &fixtureStarter{url: server.URL}}})
	defer e.Close()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	waitMaintenanceFixture(t, e)
	gate, _ := budget.New(store, e)
	cfg := budget.Config{Enforce: true, WindowDays: 30, Providers: []budget.ProviderBudget{{Provider: "claude", MonthlyUSD: 0.5}}}
	if err := gate.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	processed := make(chan struct{}, 8)
	clock := &runtimeClockFixture{make(chan clockRequest)}
	runtime, err := StartRuntime(ctx, RuntimeOptions{Engine: e, Sessions: repo, Manager: runtimeManager(t, repo, bus), Events: bus, Budgets: gate, Tailer: TailerOptions{Home: t.TempDir(), WatchFactory: runtimeWatchFactory}, Clock: clock, onBudgetTick: func() { processed <- struct{}{} }})
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	nextClock(t, clock, 3)
	tick := func() {
		if _, err := bus.Publish(events.UsageMetricsTick{TS: "2026-10-23T01:02:03Z"}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-processed:
		case <-time.After(3 * time.Second):
			t.Fatal("budget tick not processed")
		}
	}
	crossings := func() []events.BudgetExceeded {
		out := []events.BudgetExceeded{}
		for {
			event, err := observer.TryRecv()
			if err != nil {
				break
			}
			switch e := event.(type) {
			case events.BudgetExceeded:
				out = append(out, e)
			case *events.BudgetExceeded:
				out = append(out, *e)
			}
		}
		return out
	}
	if parked, err := e.ClickHouse().MaybePark(ctx, 0); err != nil || !parked {
		t.Fatal(parked, err)
	}
	tick()
	if out := crossings(); len(out) != 0 || scans.Load() != 0 || !e.ClickHouse().Parked() {
		t.Fatal(out, scans.Load())
	}
	// Same source stamp must be retried after an unavailable parked check.
	if _, err = e.QueryRows(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	tick()
	out := crossings()
	if len(out) != 1 || out[0].Direction != "exceeded" || out[0].Provider != "claude" || out[0].WorkspaceID != "" || float64(out[0].SpendUSD) != 1 || float64(out[0].CapUSD) != 0.5 || scans.Load() != 1 {
		t.Fatal(out, scans.Load())
	}
	tick()
	if out = crossings(); len(out) != 0 || scans.Load() != 1 {
		t.Fatal("unchanged stamp rescanned/re-alerted", out, scans.Load())
	}
	cfg.Providers[0].MonthlyUSD = 2
	if err = gate.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	tick()
	out = crossings()
	if len(out) != 1 || out[0].Direction != "recovered" || float64(out[0].CapUSD) != 2 {
		t.Fatal(out)
	}
	if parked, err := e.ClickHouse().MaybePark(ctx, 0); err != nil || !parked {
		t.Fatal(parked, err)
	}
	cfg.Enforce = false
	gate.SaveConfig(ctx, cfg)
	tick()
	if out = crossings(); len(out) != 0 {
		t.Fatal(out)
	}
	cfg.Enforce = true
	cfg.Providers[0].MonthlyUSD = 0.5
	gate.SaveConfig(ctx, cfg)
	tick()
	out = crossings()
	if len(out) != 1 || out[0].Direction != "exceeded" || !e.ClickHouse().Parked() || scans.Load() != 1 {
		t.Fatal("reactivation/cached parked source check", out, scans.Load())
	}
}
