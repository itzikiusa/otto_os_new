package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Preserve the pinned Rust driver's original 200k × 1000-byte fixture, cap101,
// last-row, quarter-stream and exact tagged KILL assertions. The SQL uses the
// checked-in actual parser recording; the reader/transport path is unchanged.
func TestSourceLiteralHugeReplyCap101QuarterStreamAndExactKill(t *testing.T) {
	const totalRows = 200000
	var written atomic.Int64
	finished := make(chan struct{})
	killed := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(body), "KILL QUERY") {
			select {
			case killed <- string(body):
			default:
			}
			return
		}
		defer close(finished)
		w.Header().Set("Connection", "close")
		head := compactReply(nil, "")
		head = head[:strings.LastIndex(head, "\t[\n")+3]
		out := []byte(head)
		pad := strings.Repeat("x", 1000)
		for i := 0; i < totalRows; i++ {
			out = fmt.Appendf(out, "\t\t[%d, %q],\n", i, pad)
			if len(out) >= 64*1024 {
				if _, e := w.Write(out); e != nil {
					return
				}
				w.(http.Flusher).Flush()
				out = out[:0]
			}
			written.Store(int64(i + 1))
		}
	}))
	defer server.Close()
	cfg := httpFixtureConfig(t, server.URL)
	client, e := buildHTTPClient(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{QueryID: "otto-q1"})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := conn.queryCapped(context.Background(), "SELECT 1 FORMAT CSV", 101)
	if e != nil {
		t.Fatal(e)
	}
	if len(raw.Data) != 101 || !raw.Prepared || !raw.Partial || raw.TruncatedBytes {
		t.Fatalf("source capped result: %+v", raw)
	}
	if raw.Data[100][0] != json.Number("100") {
		t.Fatal("source last retained row", raw.Data[100])
	}
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("writer did not observe hang-up")
	}
	if rows := written.Load(); rows >= totalRows/4 {
		t.Fatalf("reader consumed too much: server wrote %d rows", rows)
	}
	select {
	case sql := <-killed:
		if sql != "KILL QUERY WHERE query_id = 'otto-q1'" {
			t.Fatal(sql)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no exact source KILL QUERY sent")
	}
}

type sourceLiteralChunkReader struct {
	data  []byte
	split int
}

func (r *sourceLiteralChunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), r.split, len(r.data))
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}
func sourceLiteralPacked(t *testing.T, plain string) []byte {
	t.Helper()
	enc, e := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(3)))
	if e != nil {
		t.Fatal(e)
	}
	defer enc.Close()
	return enc.EncodeAll([]byte(plain), nil)
}
func TestSourceLiteralZstd5000RowsAllOriginalChunkSplits(t *testing.T) {
	rows := make([]string, 5000)
	for i := range rows {
		rows[i] = fmt.Sprintf("[%d, %q]", i, fmt.Sprintf("row %d", i))
	}
	plain := compactReply(rows, "")
	packed := sourceLiteralPacked(t, plain)
	if len(packed)*5 >= len(plain) {
		t.Fatal("JSONCompact compresses less than original 5x", len(packed), len(plain))
	}
	for _, split := range []int{1, 7, 4096, len(packed)} {
		t.Run(fmt.Sprint(split), func(t *testing.T) {
			var out bytes.Buffer
			e := decodeWindows(context.Background(), &sourceLiteralChunkReader{packed, split}, "zstd", false, func(p []byte) (bool, error) { _, e := out.Write(p); return true, e })
			if e != nil || out.String() != plain {
				t.Fatal("original split exact bytes", split, e, out.Len(), len(plain))
			}
		})
	}
	var out bytes.Buffer
	e := decodeWindows(context.Background(), strings.NewReader("abc"), "", false, func(p []byte) (bool, error) { _, e := out.Write(p); return true, e })
	if e != nil || out.String() != "abc" {
		t.Fatal(out.String(), e)
	}
	for _, fixture := range []struct{ encoding, body string }{{"br", "abc"}, {"zstd", "definitely not zstd"}} {
		if e := decodeWindows(context.Background(), strings.NewReader(fixture.body), fixture.encoding, false, func([]byte) (bool, error) { return true, nil }); e == nil {
			t.Fatal("source invalid encoding/body accepted", fixture)
		}
	}
}
func TestSourceLiteralServerRowCapOnlyWhenSetAndCompressedTwoRows(t *testing.T) {
	var mu sync.Mutex
	var seen []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query())
		mu.Unlock()
		io.WriteString(w, compactReply([]string{`[1,"a"]`}, ""))
	}))
	defer server.Close()
	cfg := httpFixtureConfig(t, server.URL)
	client, e := buildHTTPClient(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = conn.queryCapped(context.Background(), "SELECT 1 FORMAT CSV", 5); e != nil {
		t.Fatal(e)
	}
	conn, e = newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{RowCap: capPointer(5)})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := conn.queryCapped(context.Background(), "SELECT 1 FORMAT CSV", 5)
	if e != nil || len(raw.Data) != 1 || raw.BytesRead != 16 {
		t.Fatal(raw, e)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0].Has("max_result_rows") || seen[1].Get("max_result_rows") != "5" || seen[1].Get("result_overflow_mode") != "break" {
		t.Fatal(seen)
	}
}
func TestSourceLiteralCompressedReplyTwoRowsAndRequestCompression(t *testing.T) {
	packed := sourceLiteralPacked(t, compactReply([]string{`[1,"a"]`, `[2,"b"]`}, ""))
	var compression atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		compression.Store(r.URL.Query().Get("enable_http_compression") == "1")
		w.Header().Set("Content-Encoding", "zstd")
		w.Write(packed)
	}))
	defer server.Close()
	cfg := httpFixtureConfig(t, server.URL)
	client, e := buildHTTPClient(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := conn.queryCapped(context.Background(), "SELECT 1 FORMAT CSV", 10)
	if e != nil || len(raw.Data) != 2 {
		t.Fatal(raw, e)
	}
	if raw.Data[1][1] != "b" || !compression.Load() {
		t.Fatal(raw, compression.Load())
	}
}

func TestSourceLiteralReadonlyThreeRequestsSharedMemoAndForgedBarrier(t *testing.T) {
	for _, profile := range []string{"1", "0"} {
		t.Run("profile"+profile, func(t *testing.T) {
			type request struct{ sql, readonly string }
			var mu sync.Mutex
			var seen []request
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				seen = append(seen, request{string(body), r.URL.Query().Get("readonly")})
				mu.Unlock()
				if string(body) == readonlyProbeSQL {
					io.WriteString(w, profile+"\n")
					return
				}
				if r.URL.Query().Get("readonly") == "2" {
					w.WriteHeader(500)
					io.WriteString(w, "Code: 164. DB::Exception: Cannot modify 'readonly' setting in readonly mode. (READONLY)")
					return
				}
				io.WriteString(w, "1\n")
			}))
			defer server.Close()
			cfg := httpFixtureConfig(t, server.URL)
			client, e := buildHTTPClient(cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer client.CloseIdleConnections()
			owner := newConnections(actualFormatParser(t))
			defer owner.close("k1")
			memo := owner.memo("k1")
			if owner.memo("k1") != memo || owner.memo("k2").Load() {
				t.Fatal("memo cache-key isolation")
			}
			conn, e := newHTTPConnection(cfg, client, actualFormatParser(t), httpOptions{ReadonlyRefused: memo})
			if e != nil {
				t.Fatal(e)
			}
			if conn.readonly {
				t.Fatal("plain connection incorrectly readonly")
			}
			conn.readonly = true
			if profile == "1" {
				for i := 0; i < 3; i++ {
					response, e := conn.sendChecked(context.Background(), "SELECT 1")
					if e != nil {
						t.Fatal(e)
					}
					body, e := conn.readCapped(context.Background(), response)
					response.Body.Close()
					if e != nil || body != "1\n" {
						t.Fatal(body, e)
					}
				}
				if !memo.Load() || !owner.memo("k1").Load() || owner.memo("k2").Load() {
					t.Fatal("readonly memo not shared or leaked")
				}
			} else {
				for _, sql := range []string{"SELECT throwIf(1, 'Code: 164. Cannot modify ''readonly'' setting')", "SELECT 1"} {
					response, e := conn.sendChecked(context.Background(), sql)
					if response != nil {
						response.Body.Close()
					}
					if e == nil {
						t.Fatal("forged refusal switched off barrier", sql)
					}
				}
				if memo.Load() {
					t.Fatal("forged refusal memoized")
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if profile == "1" {
				count := 0
				for _, r := range seen {
					if r.readonly == "2" {
						count++
					}
				}
				if len(seen) != 5 || count != 1 {
					t.Fatal("source three requests must use five roundtrips, one readonly attempt", seen)
				}
			} else {
				barrierSeen := false
				for _, r := range seen {
					if r.sql == "SELECT 1" && r.readonly == "2" {
						barrierSeen = true
					}
					if r.readonly != "2" && (r.sql == "SELECT 1" || strings.Contains(r.sql, "throwIf")) {
						t.Fatal("forged request retried without readonly barrier", seen)
					}
				}
				if !barrierSeen {
					t.Fatal("later SELECT omitted readonly", seen)
				}
			}
		})
	}
}
