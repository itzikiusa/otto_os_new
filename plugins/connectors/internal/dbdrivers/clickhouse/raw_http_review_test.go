package clickhouse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceRawReviewPreflightNeverRedirectsCredentials(t *testing.T) {
	var seen atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-ClickHouse-Key") == "synthetic-review-key" {
			seen.Add(1)
		}
		http.Error(w, "redirect destination", http.StatusBadRequest)
	}))
	defer destination.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	driver, err := New(runParser(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg := httpFixtureConfig(t, origin.URL)
	secret := "synthetic-review-key"
	cfg.Password = &secret
	defer driver.Close(context.Background(), cfg.CacheKey())
	_, err = driver.RawCapabilities(context.Background(), cfg)
	if err == nil {
		t.Fatal("redirect should fail")
	}
	if seen.Load() != 0 {
		t.Fatalf("raw preflight forwarded ClickHouse credential to redirect destination (%d requests)", seen.Load())
	}
}

type sourceRawUpload struct {
	left   atomic.Int64
	eof    atomic.Bool
	closed atomic.Bool
}

func (r *sourceRawUpload) Read(p []byte) (int, error) {
	if r.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	if r.left.Load() == 0 {
		r.eof.Store(true)
		return 0, io.EOF
	}
	n := len(p)
	if int64(n) > r.left.Load() {
		n = int(r.left.Load())
	}
	for i := 0; i < n; i++ {
		p[i] = 'x'
	}
	r.left.Add(-int64(n))
	return n, nil
}
func (r *sourceRawUpload) Close() error { r.closed.Store(true); return nil }
func TestSourceRawReviewUploadMustObserveInputEOFBeforeSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("query_id") != "" {
			w.Header().Set("Content-Type", "application/x-ndjson;payload=base64")
			io.WriteString(w, "{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\"}}\n")
			w.(http.Flusher).Flush()
			return
		}
		b, _ := io.ReadAll(r.Body)
		if !rawTestMetadata(w, string(b)) {
			http.Error(w, "unknown preflight", 400)
		}
	}))
	defer server.Close()
	driver, err := New(runParser(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	source := &sourceRawUpload{}
	source.left.Store(64 << 20)
	result, err := driver.RawImport(context.Background(), cfg, RawImportRequest{Table: "fixture", Options: RawOptions{Format: "RowBinary", QueryID: "independent-early-upload"}}, source)
	if err == nil && !source.eof.Load() {
		t.Fatalf("reported successful import before full source EOF: completion=%q bytes=%v unread=%d", result.Completion, result.Bytes, source.left.Load())
	}
}

type sourceRawShortWriter struct{}

func (sourceRawShortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}
func TestSourceRawReviewShortWritesAndReadTruncationNeverComplete(t *testing.T) {
	wire := "{\"packet\":\"data\",\"data\":\"YWJjZA==\"}\n{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\"}}\n"
	got, err := copyFramedHTTP(context.Background(), strings.NewReader(wire), sourceRawShortWriter{}, "RowBinary", "")
	if err == nil || got.Completion != "" {
		t.Fatal("framed short write completed", got, err)
	}
	_, err = copyTaggedHTTP(context.Background(), strings.NewReader("artifact"), sourceRawShortWriter{}, "0123456789ABCDEF")
	if err == nil {
		t.Fatal("tagged short write completed")
	}
	for _, n := range []int{0, 1, 30, 50, len(wire) - 2} {
		got, err = copyFramedHTTP(context.Background(), strings.NewReader(wire[:n]), io.Discard, "RowBinary", "")
		if err == nil || got.Completion != "" {
			t.Fatalf("truncated frame completed n=%d got=%#v err=%v", n, got, err)
		}
	}
}
