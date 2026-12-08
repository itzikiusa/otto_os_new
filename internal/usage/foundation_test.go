package usage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfigSourceWholeDefault(t *testing.T) {
	d := DefaultConfig()
	if !d.Enabled || d.RetentionDays != 180 || d.MetricsIntervalSecs != 60 || d.ClickHousePath != nil {
		t.Fatal(d)
	}
	for _, raw := range []string{`null`, `{}`, `{"enabled":false,"retention_days":7}`, `{"enabled":true,"retention_days":-1,"metrics_interval_secs":2}`, `{"enabled":true,"retention_days":7,"metrics_interval_secs":null}`} {
		if got := ConfigFromJSON([]byte(raw)); !reflect.DeepEqual(got, d) {
			t.Fatalf("%s => %#v", raw, got)
		}
	}
	got := ConfigFromJSON([]byte(`{"enabled":false,"retention_days":0,"metrics_interval_secs":0,"clickhouse_path":"fixture"}`))
	if got.Enabled || got.RetentionDays != 0 || got.MetricsIntervalSecs != 0 || *got.ClickHousePath != "fixture" {
		t.Fatal(got)
	}
}

type fixtureProcess struct{ stopped atomic.Int32 }

func (p *fixtureProcess) PID() int                   { return 424242 }
func (p *fixtureProcess) Alive() bool                { return p.stopped.Load() == 0 }
func (p *fixtureProcess) Stop(context.Context) error { p.stopped.Add(1); return nil }

type fixtureStarter struct {
	url      string
	starts   atomic.Int32
	mu       sync.Mutex
	children []*fixtureProcess
}

func (s *fixtureStarter) Start(_ context.Context, _, _ string) (Process, string, error) {
	p := &fixtureProcess{}
	s.mu.Lock()
	s.children = append(s.children, p)
	s.mu.Unlock()
	s.starts.Add(1)
	return p, s.url, nil
}
func openFixture(t *testing.T, h http.Handler) (*ClickHouse, *fixtureStarter) {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	starter := &fixtureStarter{url: server.URL}
	ch, err := StartClickHouse(context.Background(), "private-fixture", t.TempDir(), ClickHouseOptions{Starter: starter})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ch.Close() })
	return ch, starter
}

func TestHTTPExactSettingsRowsAndInsert(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.URL.RawQuery+"|"+string(b))
		mu.Unlock()
		w.Header().Set("X-ClickHouse-Summary", `{"read_rows":"13"}`)
		if strings.Contains(string(b), "FORMAT JSONEachRow") {
			io.WriteString(w, "{\"n\":18446744073709551615}\n\n[true,null]\n")
		}
	}))
	ctx := context.Background()
	if err := ch.Exec(ctx, "-- heading; ignored\nCREATE A;\nCREATE B -- trailing\n;"); err != nil {
		t.Fatal(err)
	}
	rows, err := ch.QueryRows(ctx, "SELECT n")
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].(map[string]any)["n"] != json.Number("18446744073709551615") || len(rows) != 2 {
		t.Fatal(rows)
	}
	if err = ch.InsertNDJSON(ctx, "events", "{\"n\":1}\n"); err != nil {
		t.Fatal(err)
	}
	if err = ch.InsertNDJSON(ctx, "events", " \n\t"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 4 || seen[0] != "wait_end_of_query=1|CREATE A" || seen[1] != "wait_end_of_query=1|CREATE B" || seen[2] != "output_format_json_quote_64bit_integers=0&prefer_column_name_to_alias=1|SELECT n\nFORMAT JSONEachRow" {
		t.Fatal(seen)
	}
	if !strings.Contains(seen[3], "date_time_input_format=best_effort&async_insert=1&wait_for_async_insert=1&async_insert_busy_timeout_ms=10000|") {
		t.Fatal(seen[3])
	}
	stats := ch.Stats()
	if stats.Queries != 3 || stats.ReadRows != 39 {
		t.Fatal(stats)
	}
}
func TestHTTPCompletionAndJSONErrors(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		badJSON    bool
	}{{"late", "late query failure", 500, false}, {"surrogate", `{"s":"\ud800"}`, 200, true}, {"truncated", `{"n":`, 200, true}} {
		t.Run(tc.name, func(t *testing.T) {
			ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); io.WriteString(w, tc.body) }))
			var err error
			if tc.badJSON {
				_, err = ch.QueryRows(context.Background(), "SELECT n")
			} else {
				err = ch.Exec(context.Background(), "CREATE A")
			}
			if err == nil {
				t.Fatal("accepted incomplete/error response")
			}
		})
	}
	t.Run("truncatedHTTP200", func(t *testing.T) {
		ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "short")
		}))
		if err := ch.Exec(context.Background(), "CREATE A"); err == nil || !strings.Contains(err.Error(), "response body") {
			t.Fatal(err)
		}
	})
}
func TestParkLeasesAndSingleWake(t *testing.T) {
	ch, s := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "{}\n") }))
	ctx := context.Background()
	lease, err := ch.WakeBackground(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := ch.MaybePark(ctx, 0); ok || err != nil {
		t.Fatal(ok, err)
	}
	lease.Close()
	lease.Close()
	if ok, err := ch.MaybePark(ctx, 0); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !ch.ServerAlive() || ch.TryKeepAwakeBackground() != nil {
		t.Fatal("park source state")
	}
	if ok, err := ch.InsertNDJSONBackground(ctx, "t", "{}\n"); ok || err != nil {
		t.Fatal(ok, err)
	}
	if rows, ran, err := ch.QueryRowsBackground(ctx, "SELECT 1", false); rows != nil || ran || err != nil {
		t.Fatal(rows, ran, err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, e := ch.WakeBackground(ctx)
			if e != nil {
				t.Error(e)
				return
			}
			l.Close()
		}()
	}
	wg.Wait()
	if s.starts.Load() != 2 {
		t.Fatal(s.starts.Load())
	}
	if ch.Stats().Parks != 1 || ch.Stats().Restarts != 1 {
		t.Fatal(ch.Stats())
	}
}
func TestSchemaAndMetadataSource(t *testing.T) {
	sql := SchemaSQL(0)
	for _, s := range []string{"PARTITION BY toYYYYMM(event_date)", "PARTITION BY toYYYYMM(metric_date)", "INTERVAL 1 DAY", "ttl_only_drop_parts = 1, old_parts_lifetime = 60"} {
		if !strings.Contains(sql, s) {
			t.Fatal(s)
		}
	}
	if strings.Count(AddWorkrefColumnsSQL(), "ADD COLUMN IF NOT EXISTS") != 9 || strings.Count(AlterTTLSQL(90), "materialize_ttl_after_modify = 0") != 3 {
		t.Fatal("additive DDL")
	}
	durable := IngestionSchemaSQL(180)
	if !strings.Contains(durable, "ReplacingMergeTree") || !strings.Contains(durable, "SELECT * EXCEPT(event_id) FROM usage_events_durable FINAL") {
		t.Fatal(durable)
	}
	dir := t.TempDir()
	if err := EnsureDefaultMetadata(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "metadata"), 0700); err != nil {
		t.Fatal(err)
	}
	uuid := "12345678-1234-1234-1234-123456789abc"
	if err := os.Symlink("../store/"+uuid, filepath.Join(dir, "metadata/default")); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultMetadata(dir); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "metadata/default.sql"))
	if string(b) != "ATTACH DATABASE _ UUID '"+uuid+"'\nENGINE = Atomic\n" {
		t.Fatal(string(b))
	}
	cfg, err := WriteServerConfig(dir, 18123)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(cfg)
	if !strings.Contains(string(b), "<http_port>18123</http_port>") || !strings.Contains(string(b), "<listen_host>127.0.0.1</listen_host>") {
		t.Fatal(string(b))
	}
}
func TestEngineActualSinkAndDisabled(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "FORMAT JSONEachRow") {
			io.WriteString(w, "{\"value\":7}\n")
		}
	}))
	defer server.Close()
	starter := &fixtureStarter{url: server.URL}
	e := StartEngine(context.Background(), DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: starter}, IdleCheck: time.Hour})
	defer e.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if !e.Available() {
		t.Fatal("not available")
	}
	if err := e.Exec(ctx, "CREATE monitor"); err != nil {
		t.Fatal(err)
	}
	if err := e.InsertNDJSON(ctx, "monitor", "{}\n"); err != nil {
		t.Fatal(err)
	}
	rows, err := e.QueryRows(ctx, "SELECT value")
	if err != nil || rows[0].(map[string]any)["value"] != json.Number("7") {
		t.Fatal(rows, err)
	}
	if calls.Load() < 10 {
		t.Fatal("schema did not precede available", calls.Load())
	}
	disabled := DefaultConfig()
	disabled.Enabled = false
	d := StartEngine(context.Background(), disabled, t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: starter}})
	defer d.Close()
	if err := d.WaitReady(ctx); err == nil || d.Available() {
		t.Fatal("disabled should be unavailable", err)
	}
	if err := d.Exec(ctx, "x"); err == nil || !strings.Contains(err.Error(), "usage engine offline") {
		t.Fatal(err)
	}
	if starter.starts.Load() != 1 {
		t.Fatal("disabled spawned")
	}
}

func TestHTTPTextUsesRustLossyUTF8Grouping(t *testing.T) {
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte{'{', '"', 's', '"', ':', '"', 0xff, 0xff, '"', '}', '\n'})
	}))
	rows, err := ch.QueryRows(context.Background(), "SELECT s")
	if err != nil || len(rows) != 1 || rows[0].(map[string]any)["s"] != "\ufffd\ufffd" {
		t.Fatal(rows, err)
	}
}

// Source startup publishes availability before one-time compaction completes.
// Tests that explicitly force a park first join that legitimate foreground job;
// an in-flight compaction must continue to prevent parking.
func waitMaintenanceFixture(t *testing.T, e *Engine) {
	t.Helper()
	e.reinit.Lock()
	job := e.maintenance
	e.reinit.Unlock()
	if job == nil {
		return
	}
	select {
	case <-job.done:
	case <-time.After(30 * time.Second):
		t.Fatal("fixture maintenance did not finish")
	}
}
