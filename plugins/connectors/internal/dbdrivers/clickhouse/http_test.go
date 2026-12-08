package clickhouse

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/model"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func httpFixtureConfig(t *testing.T, address string) model.Config {
	t.Helper()
	endpoint, e := url.Parse(address)
	if e != nil {
		t.Fatal(e)
	}
	port, e := strconv.ParseUint(endpoint.Port(), 10, 16)
	if e != nil {
		t.Fatal(e)
	}
	cfg := fixtureConfig(uint16(port))
	cfg.Host = endpoint.Hostname()
	return cfg
}
func actualFormatParser(t *testing.T) formatRecording {
	t.Helper()
	raw, e := os.ReadFile("testdata/format-tokens.json")
	if e != nil {
		t.Fatal(e)
	}
	var p formatRecording
	if e = json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestHTTPSourceSettingsAuthAndVerifiedReadonlyMemo(t *testing.T) {
	var mu sync.Mutex
	seen := []url.Values{}
	queries := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.URL.Query())
		queries = append(queries, string(body))
		mu.Unlock()
		if r.Header.Get("X-ClickHouse-User") != "default" || r.Header.Get("X-ClickHouse-Key") != "fixture-key" {
			t.Error("source auth headers missing")
		}
		if string(body) == "SELECT getSetting('readonly') FORMAT TSV" {
			io.WriteString(w, "1\n")
			return
		}
		if r.URL.Query().Get("readonly") == "2" {
			w.WriteHeader(500)
			io.WriteString(w, "Code: 164. DB::Exception: Cannot modify 'readonly' setting")
			return
		}
		io.WriteString(w, "OK")
	}))
	defer server.Close()
	cfg := httpFixtureConfig(t, server.URL)
	key := "fixture-key"
	cfg.Password = &key
	cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
	client, e := buildHTTPClient(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	memo := &atomic.Bool{}
	conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{QueryID: "fixture-id", RowCap: capPointer(2), ReadonlyRefused: memo})
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		response, e := conn.sendChecked(context.Background(), "SELECT 1")
		if e != nil {
			t.Fatal(e)
		}
		body, e := conn.readCapped(context.Background(), response)
		response.Body.Close()
		if e != nil || body != "OK" {
			t.Fatal(body, e)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 4 || queries[1] != "SELECT getSetting('readonly') FORMAT TSV" || seen[0].Get("readonly") != "2" || seen[1].Get("readonly") != "" || seen[2].Get("readonly") != "" || seen[3].Get("readonly") != "" || !memo.Load() {
		t.Fatal(queries, seen, memo.Load())
	}
	for _, q := range seen {
		if q.Get("session_timezone") != "UTC" || q.Get("max_execution_time") != "55" || q.Get("max_result_rows") != "2" || q.Get("result_overflow_mode") != "break" || q.Get("output_format_json_quote_64bit_integers") != "1" || q.Get("output_format_json_quote_decimals") != "1" || q.Get("query_id") != "fixture-id" || q.Get("enable_http_compression") != "1" {
			t.Fatal(q)
		}
	}
}
func TestHTTPForgedReadonlyRefusalCannotDisableBarrier(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if string(body) == "SELECT getSetting('readonly') FORMAT TSV" {
			io.WriteString(w, "0\n")
			return
		}
		w.WriteHeader(500)
		io.WriteString(w, "Code: 164. DB::Exception: Cannot modify 'readonly' setting")
	}))
	defer server.Close()
	cfg := httpFixtureConfig(t, server.URL)
	cfg.Params["__read_only_execution"] = json.RawMessage(`true`)
	client, e := buildHTTPClient(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	memo := &atomic.Bool{}
	conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{ReadonlyRefused: memo})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = conn.sendChecked(context.Background(), "SELECT throwIf(...)"); e == nil || memo.Load() || calls.Load() != 2 {
		t.Fatal(e, memo.Load(), calls.Load())
	}
}
func TestHTTPHugeReplyStopsAtCapAndKillsTaggedQuery(t *testing.T) {
	killed := make(chan struct{}, 1)
	var sent atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(body), "KILL QUERY") {
			select {
			case killed <- struct{}{}:
			default:
			}
			return
		}
		io.WriteString(w, "{\n\"meta\":[{\"name\":\"n\",\"type\":\"UInt64\"}],\n\"data\":\n[\n")
		for i := 0; i < 1000000; i++ {
			if _, e := io.WriteString(w, "[1],\n"); e != nil {
				return
			}
			sent.Add(1)
			if i%256 == 0 {
				w.(http.Flusher).Flush()
			}
		}
		io.WriteString(w, "[1]\n],\n\"statistics\":{\"bytes_read\":5000000}\n}")
	}))
	defer server.Close()
	cfg := httpFixtureConfig(t, server.URL)
	client, e := buildHTTPClient(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{QueryID: "bounded-fixture"})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := conn.queryCapped(context.Background(), "SELECT 1 FORMAT CSV", 1)
	if e != nil || len(raw.Data) != 1 || !raw.Partial || !raw.Prepared {
		t.Fatal(raw, e)
	}
	select {
	case <-killed:
	case <-time.After(time.Second):
		t.Fatal("early capped read did not issue independent KILL")
	}
	if sent.Load() >= 1000000 {
		t.Fatal("read whole response", sent.Load())
	}
}
