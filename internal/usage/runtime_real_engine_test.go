package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/activitymodel"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/transcript"
	"otto/internal/usage/budget"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"otto/internal/usage/tailer"
	"otto/internal/workspaces"
)

type coordinatorUsageNativeWatch struct {
	inner tailer.WatchStream
	done  chan struct{}
	once  sync.Once
	err   error
}

func (w *coordinatorUsageNativeWatch) EnsureRoots(roots []string) { w.inner.EnsureRoots(roots) }
func (w *coordinatorUsageNativeWatch) Close() error {
	w.once.Do(func() { w.err = w.inner.Close(); close(w.done) })
	return w.err
}

// This gate is never part of an implicit installer or normal portable suite. An
// explicit existing binary opts into real native watcher/sampler and ClickHouse;
// unsupported native adapters fail rather than substituting synthetic data.
func TestCoordinatorRealClickHouseRuntimeTailerReinitAndClose(t *testing.T) {
	binary := os.Getenv("OTTO_USAGE_TEST_CLICKHOUSE")
	if binary == "" {
		t.Skip("coordinator-only: set explicit existing OTTO_USAGE_TEST_CLICKHOUSE")
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(binary) {
		t.Fatalf("explicit ClickHouse binary must be an existing absolute regular file: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "owned-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	owner, err := identity.New(store).Create(ctx, "private-runtime-owner", "fixture-hash", "Private runtime", true)
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := workspaces.New(store).Create(ctx, "Private usage runtime", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	repo := sessionsrepo.New(store)
	providerID := "private-runtime-provider-session"
	session, err := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: workspace.ID, CreatedBy: owner.ID, Kind: sessionmodel.Agent, Provider: "claude", ProviderSessionID: &providerID, Title: "private usage fixture", CWD: workspace.RootPath, Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(workspace.RootPath), providerID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(128)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(name string) (string, bool) {
		if name == "HOME" {
			return home, true
		}
		if name == "PATH" {
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(repo, bus, providers, sessionmanager.Options{Home: home, DataDir: data, Isolated: true})
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, _, err := manager.ShutdownForRestart(stop); err != nil {
			t.Error(err)
		}
	}()
	cfg := DefaultConfig()
	cfg.ClickHousePath = &binary
	cfg.MetricsIntervalSecs = 5
	engine := StartEngine(ctx, cfg, data, EngineOptions{Locate: func(*string) (string, error) { return binary, nil }})
	defer engine.Close()
	if err := engine.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	gate, err := budget.New(store, engine)
	if err != nil {
		t.Fatal(err)
	}
	var watchCount atomic.Int32
	watchReady := make(chan *coordinatorUsageNativeWatch, 1)
	watchError := make(chan error, 1)
	watchFactory := func(callback func(tailer.WatchBatch)) (tailer.WatchStream, error) {
		watchCount.Add(1)
		native, err := tailer.OpenNativeWatch(callback)
		if err != nil {
			watchError <- err
			return nil, err
		}
		owned := &coordinatorUsageNativeWatch{inner: native, done: make(chan struct{})}
		watchReady <- owned
		return owned, nil
	}
	var budgetTicks atomic.Int32
	runtime, err := StartRuntime(ctx, RuntimeOptions{Engine: engine, Sessions: repo, Manager: manager, Events: bus, Budgets: gate, Tailer: TailerOptions{Home: home, RootsEnv: transcript.RootsEnv{}, WatchFactory: watchFactory}, onBudgetTick: func() { budgetTicks.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	var watch *coordinatorUsageNativeWatch
	select {
	case watch = <-watchReady:
	case err := <-watchError:
		t.Fatal("opted-in real native watcher unavailable", err)
	case <-ctx.Done():
		t.Fatal("native watcher startup", ctx.Err())
	}
	wait := func(label string, predicate func() bool) {
		t.Helper()
		deadline := time.Now().Add(35 * time.Second)
		for !predicate() {
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatalf("%s did not complete (context: %v)", label, ctx.Err())
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	cursor := func() uint64 {
		raw, err := engine.IngestionCheckpoint(ctx)
		if err != nil {
			return ^uint64(0)
		}
		var checkpoint struct {
			Cursors map[string]uint64 `json:"cursors"`
		}
		if json.Unmarshal(raw, &checkpoint) != nil {
			return ^uint64(0)
		}
		offset, ok := checkpoint.Cursors[path]
		if !ok {
			return ^uint64(0)
		}
		return offset
	}
	wait("initial tailer cursor", func() bool { return cursor() == 0 })
	engine.tailer.mu.Lock()
	originalTailer := engine.tailer.child
	engine.tailer.mu.Unlock()
	firstCH := engine.ClickHouse()
	firstCH.mu.Lock()
	firstProcess := firstCH.child
	firstCH.mu.Unlock()
	if firstProcess == nil || !firstProcess.Alive() {
		t.Fatal("real ClickHouse child missing")
	}
	appendRecord := func(id string, input, output uint64) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"type": "assistant", "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "requestId": "private-request-" + id, "message": map[string]any{"id": id, "model": "claude-opus-4-1", "stop_reason": "end_turn", "usage": map[string]any{"input_tokens": input, "output_tokens": output}}})
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := file.Write(append(raw, '\n'))
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatal(writeErr, closeErr)
		}
	}
	awaitCursor := func() {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		wait("exact committed transcript cursor", func() bool { return cursor() == uint64(info.Size()) })
		if err := engine.FlushIngestion(ctx); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(sql string) []any {
		t.Helper()
		out, err := engine.QueryRows(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	durableSQL := fmt.Sprintf("SELECT event_id, workspace_id, session_id, provider, model, kind, input_tokens, output_tokens, cost_usd FROM usage_events_durable FINAL WHERE session_id='%s' ORDER BY output_tokens", session.ID)
	retainedIDs := map[int]string{}
	assertDurable := func(want int) {
		t.Helper()
		out := rows(durableSQL)
		if len(out) != want {
			t.Fatalf("durable rows %d want %d: %v", len(out), want, out)
		}
		seen := map[string]bool{}
		inputs := []uint64{11, 17}
		outputs := []uint64{7, 9}
		for i, value := range out {
			row, ok := value.(map[string]any)
			if !ok {
				t.Fatal(value)
			}
			id, _ := row["event_id"].(string)
			input, _ := reportmodel.JSONU64(row["input_tokens"])
			output, _ := reportmodel.JSONU64(row["output_tokens"])
			cost, err := strconv.ParseFloat(fmt.Sprint(row["cost_usd"]), 64)
			if id == "" || seen[id] || row["workspace_id"] != workspace.ID || row["session_id"] != session.ID || row["provider"] != "claude" || row["model"] != "claude-opus-4-1" || row["kind"] != "completion" || input != inputs[i] || output != outputs[i] || err != nil || math.Abs(cost-pricing.EstimateCost("claude-opus-4-1", input, output, 0, 0)) > 1e-12 {
				t.Fatal("exact native transcript row mismatch", row, err)
			}
			if previous, ok := retainedIDs[i]; ok && previous != id {
				t.Fatal("durable event ID changed across Reinit/append", i, previous, id)
			}
			retainedIDs[i] = id
			seen[id] = true
		}
	}
	appendRecord("one", 11, 7)
	awaitCursor()
	assertDurable(1)
	checkpointBefore, err := engine.IngestionCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Reinit(ctx, engine.Config()); err != nil {
		t.Fatal(err)
	}
	engine.tailer.mu.Lock()
	sameTailer := engine.tailer.child == originalTailer
	engine.tailer.mu.Unlock()
	checkpointAfter, err := engine.IngestionCheckpoint(ctx)
	if err != nil || !sameTailer || watchCount.Load() != 1 || !bytes.Equal(checkpointBefore, checkpointAfter) || firstProcess.Alive() {
		t.Fatal("Reinit did not retain cursor/tailer or retire old child", sameTailer, watchCount.Load(), firstProcess.Alive(), err)
	}
	assertDurable(1)
	appendRecord("two", 17, 9)
	awaitCursor()
	assertDurable(2)
	// Publish the source activity event through the real manager-backed recorder;
	// the same event makes actual native metrics sampling wanted (no fake sampler).
	detail := json.RawMessage(`{"model":"claude-opus-4-1","cost_usd":1,"usage":{"input_tokens":5,"output_tokens":6}}`)
	generation := engine.UsageGeneration()
	if _, err := bus.Publish(events.TrailAppended{WorkspaceID: workspace.ID, SessionID: session.ID, Event: activitymodel.TrailEvent{Kind: activitymodel.TrailKindTool, Detail: &detail}}); err != nil {
		t.Fatal(err)
	}
	wait("actual event recorder", func() bool { return engine.UsageGeneration() > generation })
	if !engine.FlushLegacy(ctx, true) {
		t.Fatal("actual recorder row did not flush")
	}
	totals := rows(fmt.Sprintf("SELECT count() AS n,sum(input_tokens) AS input,sum(output_tokens) AS output FROM usage_accounted WHERE session_id='%s'", session.ID))
	if len(totals) != 1 {
		t.Fatal(totals)
	}
	total := totals[0].(map[string]any)
	if total["n"] != json.Number("3") || total["input"] != json.Number("33") || total["output"] != json.Number("22") {
		t.Fatal("accounted native+recorder totals", totals)
	}
	wait("real native sampler and budget subscriber", func() bool { return budgetTicks.Load() > 0 })
	if _, err := engine.FlushMetrics(ctx); err != nil {
		t.Fatal(err)
	}
	metrics := rows("SELECT count() AS n,max(mem_total_mb)>0 AS native_memory FROM system_metrics")
	if len(metrics) != 1 {
		t.Fatal(metrics)
	}
	metric := metrics[0].(map[string]any)
	count, _ := reportmodel.JSONU64(metric["n"])
	if count < 1 || metric["native_memory"] != json.Number("1") {
		t.Fatal("real native sampler did not persist host metric", metrics)
	}
	finalCH := engine.ClickHouse()
	finalCH.mu.Lock()
	finalProcess := finalCH.child
	finalCH.mu.Unlock()
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-watch.done:
		if watch.err != nil {
			t.Fatal(watch.err)
		}
	default:
		t.Fatal("Runtime.Close returned before native watcher joined")
	}
	if engine.Available() || finalProcess == nil || finalProcess.Alive() {
		t.Fatal("Runtime.Close left real ClickHouse child alive")
	}
	if err := store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("runtime teardown closed borrowed state", err)
	}
	if _, err := StartRuntime(ctx, RuntimeOptions{Engine: engine, Sessions: repo, Manager: manager, Events: bus, Budgets: gate, Tailer: TailerOptions{Home: home}}); err == nil {
		t.Fatal("closed engine admitted another runtime")
	}
	t.Log("real native runtime validated private transcript+recorder rows, exact cursor, Reinit retention and joined watcher/sampler/child teardown; no installer or daemon mount")
}
