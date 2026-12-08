package usage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceCompactionMarkerOnlyAfterPrimarySuccess(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var primary atomic.Int32
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) == "OPTIMIZE TABLE usage_events FINAL" {
			primary.Add(1)
			if fail.Load() {
				w.WriteHeader(500)
				return
			}
		}
		if strings.Contains(string(b), "count()") {
			io.WriteString(w, `{"n":0}`+"\n")
		}
	}))
	marker := filepath.Join(ch.DataDir(), ".usage_compacted_v2")
	maybeCompact(context.Background(), ch, 180)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("failed optimization wrote marker", err)
	}
	fail.Store(false)
	maybeCompact(context.Background(), ch, 180)
	if b, err := os.ReadFile(marker); err != nil || string(b) != "ok" {
		t.Fatal(string(b), err)
	}
	maybeCompact(context.Background(), ch, 180)
	if primary.Load() != 2 {
		t.Fatal(primary.Load())
	}
}
func TestSourcePurgeDateShapeScopeAndGeneration(t *testing.T) {
	e := &Engine{}
	if err := e.PurgeClaudeTailerRows(context.Background(), "2026-01-01' OR 1=1"); err == nil {
		t.Fatal("bad date accepted")
	}
	if err := e.PurgeClaudeTailerRows(context.Background(), "0000-00-00"); err != nil {
		t.Fatal("source shape is not calendar validation", err)
	}
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		for _, part := range []string{"provider = 'claude'", "kind = 'completion'", "story_id = ''", "origin = ''", "SETTINGS mutations_sync = 2", "event_date >= '2026-01-01'"} {
			if !strings.Contains(q, part) {
				t.Error(q)
			}
		}
	}))
	e.ch = ch
	if err := e.PurgeClaudeTailerRows(context.Background(), "2026-01-01"); err != nil || e.UsageGeneration() != 1 {
		t.Fatal(err, e.UsageGeneration())
	}
}

func TestMaintenanceShutdownCancelsAndJoinsOwnedRequest(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) == "OPTIMIZE TABLE usage_events FINAL" {
			close(started)
			<-r.Context().Done()
			close(finished)
		}
	}))
	defer server.Close()
	e := StartEngine(context.Background(), DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "private", nil }, ClickHouse: ClickHouseOptions{Starter: &fixtureStarter{url: server.URL}}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("compaction not started")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("owned cancellation did not reach private peer")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "clickhouse/.usage_compacted_v2")); !os.IsNotExist(err) {
		t.Fatal("cancelled compaction marked complete", err)
	}
}
