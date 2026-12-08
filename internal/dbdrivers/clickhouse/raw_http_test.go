package clickhouse

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRawTaggedHTTPRetainsBinaryArtifactExactly(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 255, '\r', '\n', 128, 1}, 20000)
	var out bytes.Buffer
	n, e := copyTaggedHTTP(context.Background(), bytes.NewReader(payload), &out, "0123456789ABCDEF")
	if e != nil || n != uint64(len(payload)) || !bytes.Equal(out.Bytes(), payload) {
		t.Fatal(n, e, len(out.Bytes()))
	}
}
func TestRawTaggedHTTPLateExceptionAndCorruptTailFail(t *testing.T) {
	tag := "0123456789ABCDEF"
	message := "Code: 241. DB::Exception: fixture late failure\n"
	envelope := "\r\n__exception__\r\n" + tag + "\r\n" + message + fmt.Sprint(len(message)) + " " + tag + "\r\n__exception__\r\n"
	cases := []string{envelope, strings.TrimSuffix(envelope, "\r\n"), strings.Replace(envelope, fmt.Sprint(len(message))+" ", "999 ", 1), "\r\n__exception__\r\n" + tag + "\r\n"}
	for _, tail := range cases {
		var out bytes.Buffer
		_, e := copyTaggedHTTP(context.Background(), strings.NewReader("valid prefix"+tail), &out, tag)
		if e == nil || strings.Contains(out.String(), "fixture late failure") {
			t.Fatal(out.String(), e)
		}
	}
}

type rawFailedReader struct{ sent bool }

func (r *rawFailedReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, io.ErrUnexpectedEOF
	}
	r.sent = true
	return copy(p, "partial artifact"), nil
}
func TestRawTaggedHTTPNeverConvertsReadOrWriteFailureToCompletion(t *testing.T) {
	if _, e := copyTaggedHTTP(context.Background(), &rawFailedReader{}, io.Discard, "0123456789ABCDEF"); e == nil {
		t.Fatal("truncated HTTP body succeeded")
	}
	if _, e := copyTaggedHTTP(context.Background(), strings.NewReader("artifact"), rawFailWriter{}, "0123456789ABCDEF"); e == nil {
		t.Fatal("destination failure succeeded")
	}
	if _, e := copyTaggedHTTP(context.Background(), strings.NewReader("artifact"), io.Discard, ""); e == nil {
		t.Fatal("untagged HTTP succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := copyTaggedHTTP(ctx, strings.NewReader("artifact"), io.Discard, "0123456789ABCDEF"); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

type rawFailWriter struct{}

func (rawFailWriter) Write([]byte) (int, error) { return 0, errors.New("destination failed") }
func TestRawSettingsPreserveFormatKnobsButRejectOwnedControls(t *testing.T) {
	if e := validateTransferSettings(map[string]string{"input_format_skip_unknown_fields": "1", "format_schema": "catalog.proto:Message", "output_format_csv_crlf_end_of_line": "1", "max_block_size": "8192"}); e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"query", "param_secret", "role", "readonly", "READONLY", "database", "user", "password", "query_id", "session_id", "max_execution_time", "log_queries", "framing_output_format", "s3_access_key_id", "__read_only_execution", "bad-name"} {
		if e := validateTransferSettings(map[string]string{key: "0"}); e == nil {
			t.Fatal("accepted owned setting", key)
		}
	}
}

func TestRawFramedHTTPBinaryPayloadAndFinalCounters(t *testing.T) {
	wire := "{\"packet\":\"data\",\"data\":\"AP+AAQI=\"}\n{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\",\"result_bytes\":\"5\"}}\n"
	var out bytes.Buffer
	got, e := copyFramedHTTP(context.Background(), strings.NewReader(wire), &out, "RowBinary", "")
	if e != nil || !bytes.Equal(out.Bytes(), []byte{0, 255, 128, 1, 2}) || got.Rows == nil || *got.Rows != 1 || got.Bytes == nil || *got.Bytes != 5 || got.Completion != "framed-final-progress" {
		t.Fatal(got, e, out.Bytes())
	}
}
func TestRawFramedHTTPRequiresFinalAcknowledgement(t *testing.T) {
	for _, wire := range []string{
		"{\"packet\":\"data\",\"data\":\"YQ==\"}\n",
		"{\"packet\":\"progress\",\"progress\":{\"read_rows\":\"1\"}}\n",
		"{\"packet\":\"data\",\"data\":\"YQ==\"}\n{\"packet\":\"exception\",\"exception\":\"late query failure\"}\n",
		"{\"packet\":\"data\",\"data\":\"YQ==",
		"{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\"}}\n{\"packet\":\"data\",\"data\":\"YQ==\"}\n",
	} {
		if _, e := copyFramedHTTP(context.Background(), strings.NewReader(wire), io.Discard, "RowBinary", ""); e == nil {
			t.Fatal("unsafe stream succeeded", wire)
		}
	}
	// Zero counters are omitted by the official Minimal writer. A verified tag
	// and clean HTTP EOF establish transport completion for the final progress.
	result, e := copyFramedHTTP(context.Background(), strings.NewReader("{\"packet\":\"progress\",\"progress\":{\"elapsed_ns\":\"1\"}}\n"), io.Discard, "CSV", "0123456789ABCDEF")
	if e != nil || result.Completion != "framed-final-progress" {
		t.Fatal(result, e)
	}
}

func TestRawHTTPDriverStreamsSelectedFormatAndQuotesImportIdentifiers(t *testing.T) {
	var imported []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sql := string(b)
		switch {
		case sql == mapArraysProbeSQL:
			io.WriteString(w, "0\n")
			return
		case strings.Contains(sql, "system.formats"):
			io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["RowBinary",1,1]],"rows":1}`)
			return
		case strings.Contains(sql, "system.settings"):
			io.WriteString(w, `{"meta":[{"name":"name","type":"String"}],"data":[["framing_output_format"]],"rows":1}`)
			return
		}
		if r.URL.Query().Get("framing_output_format") != "JSONEachPacketBase64" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error(r.URL, r.Header)
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=UTF-8; payload=base64")
		if strings.HasPrefix(sql, "INSERT INTO") {
			prefix := "INSERT INTO `db``name`.`table``name` (`col``name`) FORMAT RowBinary\n"
			if !strings.HasPrefix(sql, prefix) {
				t.Error(sql)
				w.WriteHeader(400)
				return
			}
			imported = append([]byte(nil), b[len(prefix):]...)
		} else {
			if !strings.Contains(sql, "SELECT fixture") || !strings.HasSuffix(sql, "FORMAT RowBinary") {
				t.Error(sql)
			}
			io.WriteString(w, "{\"packet\":\"data\",\"data\":\"AP8BAg==\"}\n")
		}
		io.WriteString(w, "{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\",\"result_bytes\":\"4\"}}\n")
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	caps, e := driver.RawCapabilities(context.Background(), cfg)
	if e != nil || !caps.Framing || !caps.Import || !caps.Export {
		t.Fatal(caps, e)
	}
	var out bytes.Buffer
	result, e := driver.RawExport(context.Background(), cfg, RawExportRequest{Statement: "SELECT fixture", Options: RawOptions{Format: "RowBinary"}}, &out)
	if e != nil || !bytes.Equal(out.Bytes(), []byte{0, 255, 1, 2}) || result.Bytes == nil || *result.Bytes != 4 || result.Completion != "framed-final-progress" {
		t.Fatal(result, e, out.Bytes())
	}
	payload := []byte{0, 255, 1, 2}
	result, e = driver.RawImport(context.Background(), cfg, RawImportRequest{Database: "db`name", Table: "table`name", Columns: []string{"col`name"}, Options: RawOptions{Format: "RowBinary"}}, io.NopCloser(bytes.NewReader(payload)))
	if e != nil || !bytes.Equal(imported, payload) || result.Bytes == nil || *result.Bytes != 4 || result.Rows == nil || *result.Rows != 1 {
		t.Fatal(result, e, imported)
	}
}

func TestRawHTTPCompressedImportKeepsArtifactBytesAndSeparateGeneratedSQL(t *testing.T) {
	payload := []byte{0, 255, 128, 1, 2}
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	if _, e := gz.Write(payload); e != nil {
		t.Fatal(e)
	}
	if e := gz.Close(); e != nil {
		t.Fatal(e)
	}
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if rawTestMetadata(w, string(b)) {
			return
		}
		if r.Header.Get("Content-Encoding") != "gzip" || r.URL.Query().Get("query") != "INSERT INTO `db`.`target` FORMAT RowBinary" {
			t.Error(r.URL, r.Header, string(b))
		}
		if !bytes.Equal(b, compressed.Bytes()) {
			t.Error("artifact bytes changed", b)
		}
		reader, e := gzip.NewReader(bytes.NewReader(b))
		if e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		defer reader.Close()
		received, e = io.ReadAll(reader)
		if e != nil {
			t.Error(e)
		}
		w.Header().Set("Content-Type", "application/x-ndjson; payload=base64")
		io.WriteString(w, "{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\",\"result_bytes\":\"5\"}}\n")
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	got, e := driver.RawImport(context.Background(), cfg, RawImportRequest{Database: "db", Table: "target", Options: RawOptions{Format: "RowBinary", InputEncoding: "gzip"}}, io.NopCloser(bytes.NewReader(compressed.Bytes())))
	if e != nil || !bytes.Equal(received, payload) || got.Bytes == nil || *got.Bytes != uint64(compressed.Len()) {
		t.Fatal(got, e, received)
	}
}
func rawTestMetadata(w http.ResponseWriter, sql string) bool {
	switch {
	case sql == mapArraysProbeSQL:
		io.WriteString(w, "0\n")
		return true
	case strings.Contains(sql, "system.formats"):
		io.WriteString(w, `{"meta":[{"name":"name","type":"String"},{"name":"is_input","type":"UInt8"},{"name":"is_output","type":"UInt8"}],"data":[["RowBinary",1,1]],"rows":1}`)
		return true
	case strings.Contains(sql, "system.settings"):
		io.WriteString(w, `{"meta":[{"name":"name","type":"String"}],"data":[["framing_output_format"]],"rows":1}`)
		return true
	}
	return false
}
func TestRawHTTPExportArtifactGzipIsSeparateFromFraming(t *testing.T) {
	payload := []byte{0, 255, 128, 1, 2}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if rawTestMetadata(w, string(b)) {
			return
		}
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error(r.Header)
		}
		w.Header().Set("Content-Type", "application/x-ndjson; payload=base64")
		io.WriteString(w, "{\"packet\":\"data\",\"data\":\"AP+AAQI=\"}\n{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"1\",\"result_bytes\":\"5\"}}\n")
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	var artifact bytes.Buffer
	got, e := driver.RawExport(context.Background(), cfg, RawExportRequest{Statement: "SELECT fixture", Options: RawOptions{Format: "RowBinary", OutputEncoding: "gzip"}}, &artifact)
	if e != nil {
		t.Fatal(e)
	}
	reader, e := gzip.NewReader(bytes.NewReader(artifact.Bytes()))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	decoded, e := io.ReadAll(reader)
	if e != nil || !bytes.Equal(decoded, payload) || got.Bytes == nil || *got.Bytes != uint64(artifact.Len()) {
		t.Fatal(got, e, decoded)
	}
}

func TestRawHTTPCancellationJoinsExactOwnedQueryCleanup(t *testing.T) {
	started, killed, allowFinish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(allowFinish) }) }
	id := "owned'opaque/*id*/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sql := string(b)
		if rawTestMetadata(w, sql) {
			return
		}
		if strings.HasPrefix(sql, "KILL QUERY") {
			want := "KILL QUERY WHERE query_id = 'owned''opaque/*id*/' AND user = currentUser() ASYNC"
			if sql != want {
				t.Error(sql, want)
			}
			close(killed)
			<-allowFinish
			io.WriteString(w, "")
			return
		}
		if r.URL.Query().Get("query_id") != id {
			t.Error(r.URL)
		}
		w.Header().Set("Content-Type", "application/x-ndjson; payload=base64")
		io.WriteString(w, "{\"packet\":\"data\",\"data\":\"AQ==\"}\n")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	defer release()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	defer driver.Close(context.Background(), cfg.CacheKey())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := driver.RawExport(ctx, cfg, RawExportRequest{Statement: "SELECT fixture", Options: RawOptions{Format: "RowBinary", QueryID: id}}, io.Discard)
		done <- e
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("export never started")
	}
	cancel()
	select {
	case <-killed:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled query was not killed")
	}
	select {
	case e := <-done:
		t.Fatal("returned before owned control request finished", e)
	default:
	}
	release()
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("canceled query succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup did not finish")
	}
}
func TestRawHTTPNeverRedirectsCredentialBearingRequests(t *testing.T) {
	var redirected atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		io.WriteString(w, "secret-leaking redirect")
	}))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if rawTestMetadata(w, string(b)) {
			return
		}
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer server.Close()
	driver, e := New(runParser(t))
	if e != nil {
		t.Fatal(e)
	}
	cfg := httpFixtureConfig(t, server.URL)
	secret := "fixture-key"
	cfg.Password = &secret
	defer driver.Close(context.Background(), cfg.CacheKey())
	_, e = driver.RawExport(context.Background(), cfg, RawExportRequest{Statement: "SELECT fixture", Options: RawOptions{Format: "RowBinary"}}, io.Discard)
	if e == nil || redirected.Load() != 0 {
		t.Fatal("raw transfer followed redirect", redirected.Load(), e)
	}
}

type rawObservedReader struct {
	src  io.Reader
	read int
}

func (r *rawObservedReader) Read(p []byte) (int, error) {
	n, e := r.src.Read(p)
	r.read += n
	return n, e
}

type rawEarlyWriter struct {
	reader *rawObservedReader
	total  int
	early  bool
	writes []int
	dst    bytes.Buffer
}

func (w *rawEarlyWriter) Write(p []byte) (int, error) {
	w.writes = append(w.writes, len(p))
	if w.reader.read < w.total {
		w.early = true
	}
	return w.dst.Write(p)
}
func TestRawFramedHTTPStreamsWithinOneLargePacket(t *testing.T) {
	payload := bytes.Repeat([]byte{255, 0, 128, 10, 13}, 300000)
	wire := "{\"packet\":\"data\",\"data\":\"" + base64.StdEncoding.EncodeToString(payload) + "\"}\n{\"packet\":\"progress\",\"progress\":{\"result_rows\":\"300000\"}}\n"
	reader := &rawObservedReader{src: strings.NewReader(wire)}
	writer := &rawEarlyWriter{reader: reader, total: len(wire)}
	result, e := copyFramedHTTP(context.Background(), reader, writer, "RowBinary", "")
	if e != nil || !writer.early || !bytes.Equal(writer.dst.Bytes(), payload) || result.Bytes == nil || *result.Bytes != uint64(len(payload)) {
		t.Fatal(result, e, writer.early)
	}
	const window = 64 * 1024
	wantWrites := (len(payload) + window - 1) / window
	if len(writer.writes) != wantWrites {
		t.Fatalf("large physical packet used %d writes, want %d", len(writer.writes), wantWrites)
	}
	for _, size := range writer.writes[:len(writer.writes)-1] {
		if size != window {
			t.Fatalf("non-final destination window was %d bytes", size)
		}
	}
}

func TestRawFramedHTTPFlushesDecodedPrefixButRejectsCorruptTail(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 255, 1}, 400)
	wire := `{"packet":"data","data":"` + base64.StdEncoding.EncodeToString(payload) + `!!!!"}` +
		"\n" + `{"packet":"progress","progress":{"result_rows":"400"}}`
	var dst bytes.Buffer
	result, e := copyFramedHTTP(context.Background(), strings.NewReader(wire), &dst, "RowBinary", "")
	var malformed base64.CorruptInputError
	if !errors.As(e, &malformed) || result.Completion != "" || !bytes.Equal(dst.Bytes(), payload) {
		t.Fatalf("corrupt packet changed original error/partial artifact: completion=%q bytes=%d err=%v", result.Completion, dst.Len(), e)
	}
}

// A single bounded temporary artifact and fixed input allow stock/candidate
// comparison without a live server or measuring network, SQL, or grants.
func BenchmarkRawFramedHTTPPhysicalFile(b *testing.B) {
	payload := bytes.Repeat([]byte{255, 0, 128, 10, 13}, 300000)
	wire := `{"packet":"data","data":"` + base64.StdEncoding.EncodeToString(payload) + `"}` +
		"\n" + `{"packet":"progress","progress":{"result_rows":"300000"}}`
	dst, e := os.CreateTemp(b.TempDir(), "framed-export-")
	if e != nil {
		b.Fatal(e)
	}
	defer dst.Close()
	ctx := context.Background()
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for b.Loop() {
		if _, e := dst.Seek(0, io.SeekStart); e != nil {
			b.Fatal(e)
		}
		result, e := copyFramedHTTP(ctx, strings.NewReader(wire), dst, "RowBinary", "")
		if e != nil || result.Completion != "framed-final-progress" || result.Bytes == nil || *result.Bytes != uint64(len(payload)) {
			b.Fatalf("invalid physical artifact completion: %+v err=%v", result, e)
		}
	}
}

func TestRawArtifactEncodersKeepPayloadAndSurfaceFinalWriteErrors(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 255, 128, 1}, 10000)
	for _, encoding := range []string{"gzip", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			var artifact bytes.Buffer
			count := uint64(0)
			writer, finish, abort, e := rawArtifactOutput(context.Background(), &artifact, encoding, &count)
			if e != nil {
				t.Fatal(e)
			}
			defer abort()
			if _, e = writer.Write(payload); e != nil {
				t.Fatal(e)
			}
			if e = finish(); e != nil {
				t.Fatal(e)
			}
			var decoded []byte
			if encoding == "gzip" {
				reader, e := gzip.NewReader(bytes.NewReader(artifact.Bytes()))
				if e != nil {
					t.Fatal(e)
				}
				defer reader.Close()
				decoded, e = io.ReadAll(reader)
				if e != nil {
					t.Fatal(e)
				}
			} else {
				reader, e := zstd.NewReader(bytes.NewReader(artifact.Bytes()), zstd.WithDecoderConcurrency(1))
				if e != nil {
					t.Fatal(e)
				}
				defer reader.Close()
				decoded, e = io.ReadAll(reader)
				if e != nil {
					t.Fatal(e)
				}
			}
			if !bytes.Equal(decoded, payload) || count != uint64(artifact.Len()) {
				t.Fatal("encoded artifact changed", encoding, count, artifact.Len())
			}
			count = 0
			writer, finish, abort, e = rawArtifactOutput(context.Background(), rawFailWriter{}, encoding, &count)
			if e != nil {
				t.Fatal(e)
			}
			defer abort()
			_, writeErr := writer.Write([]byte("small artifact"))
			finishErr := finish()
			if writeErr == nil && finishErr == nil {
				t.Fatal("artifact destination failure disappeared")
			}
		})
	}
}

type rawAbortedReader struct{ src io.Reader }

func (r rawAbortedReader) Read(p []byte) (int, error) {
	n, e := r.src.Read(p)
	if e == io.EOF {
		e = io.ErrUnexpectedEOF
	}
	return n, e
}
func TestRawTaggedHTTPPreservesOnlyCompleteServerExceptionOnAbortedChunking(t *testing.T) {
	tag := "0123456789ABCDEF"
	message := "Code: 395. owned actual-wire exception marker\n"
	envelope := "\r\n__exception__\r\n" + tag + "\r\n" + message + fmt.Sprint(len(message)) + " " + tag + "\r\n__exception__\r\n"
	wire := append(bytes.Repeat([]byte("0\n"), 40000), []byte(envelope)...)
	var out bytes.Buffer
	n, e := copyTaggedHTTP(context.Background(), rawAbortedReader{bytes.NewReader(wire)}, &out, tag)
	if e == nil || !strings.Contains(e.Error(), "owned actual-wire exception marker") || !errors.Is(e, io.ErrUnexpectedEOF) || n == 0 || bytes.Contains(out.Bytes(), []byte("owned actual-wire exception marker")) {
		t.Fatal(n, e)
	}
	// An incomplete or differently tagged message cannot be promoted to a server
	// exception merely because it contains query-looking text.
	for _, tail := range []string{strings.TrimSuffix(envelope, "\r\n"), strings.ReplaceAll(envelope, tag, "DIFFERENT1234567")} {
		_, e = copyTaggedHTTP(context.Background(), rawAbortedReader{strings.NewReader(tail)}, io.Discard, tag)
		if e == nil || strings.Contains(e.Error(), "owned actual-wire exception marker") {
			t.Fatal("unvalidated exception surfaced", e)
		}
	}
}
