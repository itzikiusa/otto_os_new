package usage

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEngineSchemaFatalAndAdditiveNonfatal(t *testing.T) {
	for _, fatal := range []bool{false, true} {
		t.Run(map[bool]string{false: "additive", true: "core"}[fatal], func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				sql := string(b)
				fail := strings.HasPrefix(sql, "ALTER TABLE usage_events ADD COLUMN")
				if fatal {
					fail = strings.HasPrefix(sql, "CREATE TABLE IF NOT EXISTS usage_events (")
				}
				if fail {
					w.WriteHeader(500)
					io.WriteString(w, "private schema failure")
				}
			}))
			defer server.Close()
			s := &fixtureStarter{url: server.URL}
			e := StartEngine(context.Background(), DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}})
			defer e.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err := e.WaitReady(ctx)
			if fatal {
				if err == nil || e.Available() || s.children[0].Alive() {
					t.Fatal("fatal schema published live child", err)
				}
			} else {
				if err != nil || !e.Available() {
					t.Fatal("additive error blocked source startup", err)
				}
			}
		})
	}
}
func TestEngineDeadInsertSelfHeals(t *testing.T) {
	var inserts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT") {
			inserts.Add(1)
			w.WriteHeader(500)
			io.WriteString(w, "private insert error")
		}
	}))
	defer server.Close()
	s := &fixtureStarter{url: server.URL}
	e := StartEngine(context.Background(), DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}})
	defer e.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	p := s.children[0]
	s.mu.Unlock()
	_ = p.Stop(ctx)
	if err := e.InsertNDJSON(ctx, "monitor", "{}\n"); err == nil {
		t.Fatal("failed insert hidden")
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.C:
			t.Fatal("heal did not restart")
		case <-ticker.C:
			if s.starts.Load() == 2 && e.Available() {
				if inserts.Load() != 1 {
					t.Fatal("uncertain insert replayed")
				}
				return
			}
		}
	}
}
func TestRepartitionNeverSwapsUnverifiedRows(t *testing.T) {
	var swapped atomic.Bool
	var cleaned atomic.Bool
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sql := string(b)
		switch {
		case strings.Contains(sql, "SELECT partition_key") && strings.Contains(sql, "usage_events'"):
			io.WriteString(w, "{\"partition_key\":\"\"}\n")
		case strings.Contains(sql, "SELECT count() AS n FROM usage_events_repart"):
			io.WriteString(w, "{\"n\":9}\n")
		case strings.Contains(sql, "SELECT count() AS n FROM usage_events"):
			io.WriteString(w, "{\"n\":10}\n")
		case strings.HasPrefix(sql, "EXCHANGE TABLES"):
			swapped.Store(true)
		case strings.HasPrefix(sql, "DROP TABLE IF EXISTS usage_events_repart"):
			cleaned.Store(true)
		}
	}))
	ensurePartitioned(context.Background(), ch, 180)
	if swapped.Load() || !cleaned.Load() {
		t.Fatal("unverified row copy exchanged", swapped.Load(), cleaned.Load())
	}
}

func TestEngineOwnsConfigPath(t *testing.T) {
	path := "source-owned-path"
	config := DefaultConfig()
	config.Enabled = false
	config.ClickHousePath = &path
	entered, release := make(chan struct{}), make(chan struct{})
	observed := make(chan string, 1)
	e := StartEngine(context.Background(), config, t.TempDir(), EngineOptions{Locate: func(p *string) (string, error) { close(entered); <-release; observed <- *p; return "", nil }})
	defer e.Close()
	<-entered
	path = "caller-mutated"
	close(release)
	if got := <-observed; got != "source-owned-path" {
		t.Fatalf("constructor retained caller pointer: %s", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = e.WaitReady(ctx)
	c := e.Config()
	if c.ClickHousePath == nil || *c.ClickHousePath != "source-owned-path" {
		t.Fatal(c)
	}
	*c.ClickHousePath = "returned-mutated"
	if *e.Config().ClickHousePath != "source-owned-path" {
		t.Fatal("Config exposed mutable ownership")
	}
}
