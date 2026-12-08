package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/usage/pricing"
	"otto/internal/usage/tailer"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func hostSessions(t *testing.T) (*sessionsrepo.Repo, *state.Store) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err = store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('usage-owner','usage-owner','fixture','Owner',0,'2026-01-01T00:00:00+00:00'); INSERT INTO workspaces(id,name,root_path,created_at) VALUES('usage-workspace','Usage','/private-fixture','2026-01-01T00:00:00+00:00')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return sessionsrepo.New(store), store
}

type hostWatch struct {
	closeOnce sync.Once
	closed    chan struct{}
	callback  func(tailer.WatchBatch)
}

func (w *hostWatch) EnsureRoots([]string) {}
func (w *hostWatch) Close() error         { w.closeOnce.Do(func() { close(w.closed) }); return nil }
func eventuallyUsage(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("private usage condition timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func appendHostRecord(t *testing.T, path, id string, output uint64) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-10-23T09:10:11Z", "requestId": "request-" + id, "message": map[string]any{"id": id, "model": "claude-opus-4-1", "stop_reason": "end_turn", "usage": map[string]any{"input_tokens": 1, "output_tokens": output}}})
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(append(body, '\n')); err != nil {
		t.Fatal(err)
	}
	file.Close()
}
func TestOwnedTailerSameJournalAcrossReinitParkAndRestart(t *testing.T) {
	ctx := context.Background()
	clock := newUsageClock()
	repo, _ := hostSessions(t)
	providerID := "provider-session"
	session, err := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "usage-workspace", CreatedBy: "usage-owner", Kind: sessionmodel.Agent, Provider: "claude", ProviderSessionID: &providerID, Title: "usage fixture", CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	dir := t.TempDir()
	path := filepath.Join(home, ".claude/projects/-fixture/"+providerID+".jsonl")
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var payloadMu sync.Mutex
	var delivered []DurableEvent
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events_durable") {
			for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
				var row DurableEvent
				if err := json.Unmarshal([]byte(line), &row); err != nil {
					t.Error(err)
					continue
				}
				payloadMu.Lock()
				delivered = append(delivered, row)
				payloadMu.Unlock()
			}
		}
	}))
	defer server.Close()
	starter := &fixtureStarter{url: server.URL}
	opts := EngineOptions{Locate: func(*string) (string, error) { return "private-fixture", nil }, ClickHouse: ClickHouseOptions{Starter: starter}}
	e := StartEngine(ctx, DefaultConfig(), dir, opts)
	defer e.Close()
	if err = e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	waitMaintenanceFixture(t, e)
	var factories atomic.Int32
	ready := make(chan *hostWatch, 2)
	watchFactory := func(callback func(tailer.WatchBatch)) (tailer.WatchStream, error) {
		factories.Add(1)
		watch := &hostWatch{closed: make(chan struct{}), callback: callback}
		ready <- watch
		return watch, nil
	}
	handle, err := e.StartTailer(ctx, repo, TailerOptions{Home: home, WatchFactory: watchFactory, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	watch := <-ready
	clock.next(t, tailer.ScanInterval) // Initial scan/persist completed in the owned loop.
	if _, err = e.StartTailer(ctx, repo, TailerOptions{Home: home, WatchFactory: watchFactory, Clock: clock}); err == nil {
		t.Fatal("second owned tailer accepted")
	}
	if parked, err := e.ClickHouse().MaybePark(ctx, 0); err != nil || !parked {
		t.Fatal(parked, err)
	}
	appendHostRecord(t, path, "one", 10)
	driveUsageDebounce(t, e, clock, watch.callback, path)
	eventuallyUsage(t, func() bool { n, err := e.PendingIngestion(ctx); return err == nil && n == 1 })
	if !e.ClickHouse().Parked() {
		t.Fatal("tailer checkpoint woke parked database")
	}
	if err = e.FlushIngestion(ctx); err != nil {
		t.Fatal(err)
	}
	checkpoint, err := e.IngestionCheckpoint(ctx)
	if err != nil || len(checkpoint) == 0 {
		t.Fatal(string(checkpoint), err)
	}
	var checkpointFields map[string]json.RawMessage
	var offsets map[string]uint64
	if err = json.Unmarshal(checkpoint, &checkpointFields); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(checkpointFields["cursors"], &offsets); err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Stat(path)
	if err != nil || offsets[path] != uint64(fileInfo.Size()) {
		t.Fatal(offsets, fileInfo, err)
	}
	if err = e.Reinit(ctx, e.Config()); err != nil {
		t.Fatal(err)
	}
	waitMaintenanceFixture(t, e)
	if factories.Load() != 1 {
		t.Fatal("reinit recreated tailer", factories.Load())
	}
	appendHostRecord(t, path, "two", 20)
	driveUsageDebounce(t, e, clock, watch.callback, path)
	eventuallyUsage(t, func() bool { n, err := e.PendingIngestion(ctx); return err == nil && n == 1 })
	if err = e.FlushIngestion(ctx); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-watch.closed:
	default:
		t.Fatal("engine closed before watcher joined")
	}
	if err = handle.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = e.StartTailer(ctx, repo, TailerOptions{Home: home}); err == nil {
		t.Fatal("closed engine started tailer")
	}
	payloadMu.Lock()
	if len(delivered) != 2 {
		t.Fatal(delivered)
	}
	ids := map[string]bool{}
	for i, row := range delivered {
		if row.Event.SessionID != session.ID || row.Event.WorkspaceID != "usage-workspace" || row.Event.Provider != "claude" || row.Event.OutputTokens != uint64((i+1)*10) || row.Event.TS == nil || *row.Event.TS != "2026-10-23T09:10:11Z" || row.Event.Model != "claude-opus-4-1" || row.Event.Kind != "completion" || row.Event.InputTokens != 1 || math.Abs(row.Event.CostUSD-pricing.EstimateCost("claude-opus-4-1", 1, uint64((i+1)*10), 0, 0)) > 1e-15 || row.EventID == "" || ids[row.EventID] {
			t.Fatal(row)
		}
		ids[row.EventID] = true
	}
	payloadMu.Unlock()
	reopened := StartEngine(ctx, DefaultConfig(), dir, opts)
	defer reopened.Close()
	if err = reopened.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = reopened.StartTailer(ctx, repo, TailerOptions{Home: home, WatchFactory: watchFactory, Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	next := <-ready
	clock.next(t, tailer.ScanInterval) // Reopened journal was scanned before appending.
	eventuallyUsage(t, func() bool { return reopened.tailerStatus() != nil })
	if n, err := reopened.PendingIngestion(ctx); err != nil || n != 0 {
		t.Fatal("restart rebilled old source rows", n, err)
	}
	appendHostRecord(t, path, "three", 30)
	driveUsageDebounce(t, reopened, clock, next.callback, path)
	eventuallyUsage(t, func() bool { n, err := reopened.PendingIngestion(ctx); return err == nil && n == 1 })
	if err = reopened.FlushIngestion(ctx); err != nil {
		t.Fatal(err)
	}
	payloadMu.Lock()
	if len(delivered) != 3 || delivered[2].Event.OutputTokens != 30 || ids[delivered[2].EventID] {
		t.Fatal(delivered)
	}
	payloadMu.Unlock()
	disabled := reopened.Config()
	disabled.Enabled = false
	_ = reopened.Reinit(ctx, disabled)
	appendHostRecord(t, path, "disabled", 40)
	driveUsageDebounce(t, reopened, clock, next.callback, path)
	eventuallyUsage(t, func() bool {
		raw, err := reopened.IngestionCheckpoint(ctx)
		if err != nil {
			return false
		}
		var cp map[string]json.RawMessage
		var positions map[string]uint64
		if json.Unmarshal(raw, &cp) != nil || json.Unmarshal(cp["cursors"], &positions) != nil {
			return false
		}
		info, err := os.Stat(path)
		return err == nil && positions[path] == uint64(info.Size())
	})
	if n, err := reopened.PendingIngestion(ctx); err != nil || n != 0 || reopened.Available() {
		t.Fatal("disabled source pass recorded spend", n, err)
	}
	disabled.Enabled = true
	if err = reopened.Reinit(ctx, disabled); err != nil {
		t.Fatal(err)
	}
	waitMaintenanceFixture(t, reopened)
	appendHostRecord(t, path, "enabled-again", 50)
	driveUsageDebounce(t, reopened, clock, next.callback, path)
	eventuallyUsage(t, func() bool { n, err := reopened.PendingIngestion(ctx); return err == nil && n == 1 })
	if err = reopened.FlushIngestion(ctx); err != nil {
		t.Fatal(err)
	}
	payloadMu.Lock()
	defer payloadMu.Unlock()
	if len(delivered) != 4 || delivered[3].Event.OutputTokens != 50 || factories.Load() != 2 {
		t.Fatal(delivered, factories.Load())
	}
}
