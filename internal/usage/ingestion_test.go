package usage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/usage/model"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineDurableCommitReplayNoAckOnUncertainFailure(t *testing.T) {
	ctx := context.Background()
	var fail atomic.Bool
	fail.Store(true)
	var mu sync.Mutex
	var payloads []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events_durable") {
			mu.Lock()
			payloads = append(payloads, string(b))
			mu.Unlock()
			if fail.Load() {
				w.WriteHeader(500)
				io.WriteString(w, "private uncertain insert failure")
			}
		}
	}))
	defer server.Close()
	s := &fixtureStarter{url: server.URL}
	dir := t.TempDir()
	e := StartEngine(ctx, DefaultConfig(), dir, EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}})
	defer e.Close()
	ready, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := e.WaitReady(ready); err != nil {
		t.Fatal(err)
	}
	ev := model.Event{WorkspaceID: "w", SessionID: "s", Provider: "p", Kind: "completion", InputTokens: 1000}
	if err := e.CommitIngestion(ctx, []byte(`{"offset":123}`), []model.Event{ev}); err != nil {
		t.Fatal(err)
	}
	if err := e.FlushIngestion(ctx); err == nil {
		t.Fatal("uncertain insert acknowledged")
	}
	if n, err := e.PendingIngestion(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	fail.Store(false)
	if err := e.FlushIngestion(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := e.PendingIngestion(ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 2 || payloads[0] != payloads[1] {
		t.Fatal("original IDs/payload changed on replay", len(payloads))
	}
	var row model.DurableEvent
	if err := json.Unmarshal([]byte(payloads[0]), &row); err != nil || row.Event.TS == nil || *row.Event.TS == "" {
		t.Fatal(row, err)
	}
	if got, err := e.IngestionCheckpoint(ctx); err != nil || string(got) != `{"offset":123}` {
		t.Fatal(string(got), err)
	}
}
func TestDisabledJournalAdvancesOnlyCheckpointAndCorruptionNeverFallsBack(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultConfig()
	cfg.Enabled = false
	dir := t.TempDir()
	e := StartEngine(ctx, cfg, dir, EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	defer e.Close()
	if err := e.CommitIngestion(ctx, []byte(`{"offset":7}`), []model.Event{{WorkspaceID: "w", SessionID: "s", Provider: "p", Kind: "completion"}}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.PendingIngestion(ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if got, err := e.IngestionCheckpoint(ctx); err != nil || string(got) != `{"offset":7}` {
		t.Fatal(string(got), err)
	}
	bad := t.TempDir()
	path := filepath.Join(bad, "usage-ingestion.sqlite3")
	if err := os.WriteFile(path, []byte("corrupt evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	broken := StartEngine(ctx, cfg, bad, EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	defer broken.Close()
	if got, err := broken.IngestionCheckpoint(ctx); err == nil || got != nil {
		t.Fatal("corrupt checkpoint became empty fallback", string(got), err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "corrupt evidence" {
		t.Fatal("corrupt evidence modified")
	}
}
func TestUnavailableJournalRetainsAndParkedDeliveryDoesNotStamp(t *testing.T) {
	ctx := context.Background()
	cfg := DefaultConfig()
	e := StartEngine(ctx, cfg, t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "", nil }})
	defer e.Close()
	if err := e.CommitIngestion(ctx, []byte(`{"offset":7}`), []model.Event{{WorkspaceID: "w", SessionID: "s", Provider: "p", Kind: "k"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.FlushIngestion(ctx); err == nil || !strings.Contains(err.Error(), "usage engine unavailable; journal retained") {
		t.Fatal(err)
	}
	if n, err := e.PendingIngestion(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
}
