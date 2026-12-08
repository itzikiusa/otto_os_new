package clickhouse

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

func nativeCLIUnitConfig() model.Config {
	return model.FromConfig(dbconfig.ResolvedConfig{Engine: dbconfig.Clickhouse, Host: "127.0.0.1", Port: 9000})
}
func nativeCLIUnitOptions(t *testing.T) NativeCLITransferOptions {
	t.Helper()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	return NativeCLITransferOptions{Binary: "/never-executed", SHA256: nativeCLICatalogArtifactSHA, SpoolDirectory: dir, MaxArtifactBytes: 1 << 20, MaxDecodedBytes: 2 << 20, QualifiedFormats: []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}}}
}
func TestNativeCLICompiledCatalogAndQualifiedRemoteDirectionsStayDistinct(t *testing.T) {
	local := NativeCLILocalFormats()
	if len(local) != 111 {
		t.Fatal("root observed local catalog changed")
	}
	input, output, both := 0, 0, 0
	for _, f := range local {
		if f.Input {
			input++
		}
		if f.Output {
			output++
		}
		if f.Input && f.Output {
			both++
		}
	}
	if input != 76 || output != 97 || both != 62 {
		t.Fatal(input, output, both)
	}
	local[0].Name = "mutated"
	if NativeCLILocalFormats()[0].Name == "mutated" {
		t.Fatal("catalog caller mutated shared state")
	}
	adapter, e := newNativeCLITransfers(nativeCLIUnitOptions(t))
	if e != nil {
		t.Fatal(e)
	}
	d := &Driver{nativeCLI: adapter}
	caps := d.nativeCLICapabilities(nativeCLIUnitConfig(), []FormatInfo{{Name: "CSVWithNames", Input: true}, {Name: "JSONEachRow", Output: true}, {Name: "Parquet", Input: true, Output: true}, {Name: "RemoteOnly", Input: true, Output: true}})
	if len(caps.FileFormats) != 2 || !caps.Import || !caps.Export {
		t.Fatal(caps)
	}
	for _, f := range caps.FileFormats {
		if f.Name == "CSVWithNames" && (!f.Input || f.Output) || f.Name == "JSONEachRow" && (f.Input || !f.Output) {
			t.Fatal("direction intersection widened", f)
		}
	}
	cfg := nativeCLIUnitConfig()
	cfg.TLS.Mode = dbconfig.Required
	if got := d.nativeCLICapabilities(cfg, []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}}); got.Import || got.Export {
		t.Fatal("unqualified TLS advertised")
	}
}
func TestNativeCLITransferOptionsCopyQualificationAndRefuseInventedDirections(t *testing.T) {
	options := nativeCLIUnitOptions(t)
	adapter, e := newNativeCLITransfers(options)
	if e != nil {
		t.Fatal(e)
	}
	options.QualifiedFormats[0].Name = "mutated"
	if adapter.options.QualifiedFormats[0].Name != "CSVWithNames" {
		t.Fatal("mutable qualification alias")
	}
	for _, q := range [][]FormatInfo{{{Name: "NotInClient", Input: true}}, {{Name: "One", Output: true}}, {{Name: "CSVWithNames", Input: true}, {Name: "CSVWithNames", Output: true}}} {
		bad := nativeCLIUnitOptions(t)
		bad.QualifiedFormats = q
		if _, e := newNativeCLITransfers(bad); e == nil {
			t.Fatal("invented direction qualification accepted")
		}
	}
}
func TestNativeCLIBoundedStreamsNeverConvertLimitsOrShortWritesToSuccess(t *testing.T) {
	reader := &nativeCLIBoundedReader{ctx: context.Background(), source: strings.NewReader("12345"), maximum: 4}
	if _, e := io.ReadAll(reader); e == nil || reader.eof {
		t.Fatal("oversized input completed")
	}
	reader = &nativeCLIBoundedReader{ctx: context.Background(), source: strings.NewReader("1234"), maximum: 4}
	if b, e := io.ReadAll(reader); e != nil || string(b) != "1234" || !reader.eof {
		t.Fatal(string(b), e)
	}
	var output bytes.Buffer
	writer := &nativeCLIBoundedWriter{destination: &output, maximum: 4}
	if n, e := writer.Write([]byte("12345")); e == nil || n != 0 || output.Len() != 0 {
		t.Fatal("oversized output published")
	}
	writer = &nativeCLIBoundedWriter{destination: sourceRawShortWriter{}, maximum: 100}
	if _, e := writer.Write([]byte("12345")); !errors.Is(e, io.ErrShortWrite) {
		t.Fatal("short write accepted", e)
	}
}

// Unit session uses only in-process pipes, not a process, listener or protocol
// substitute in the real qualification. Its owner cannot join until all pipes
// are fenced, exercising the adapter's original-controller cleanup path.
func nativeCLIUnitSession(ctx context.Context, output []byte, capture *bytes.Buffer, waitError error) (*nativeCLITransferSession, chan struct{}) {
	inputReader, inputWriter := io.Pipe()
	outputReader, outputWriter := io.Pipe()
	errorReader, errorWriter := io.Pipe()
	done := make(chan struct{})
	joined := make(chan struct{})
	var closeOnce sync.Once
	go func() {
		_, _ = io.Copy(capture, inputReader)
		_ = inputReader.Close()
		_, _ = outputWriter.Write(output)
		_ = outputWriter.Close()
		_ = errorWriter.Close()
		close(done)
	}()
	session := &nativeCLITransferSession{stdin: inputWriter, stdout: outputReader, stderr: errorReader}
	session.wait = func(wait context.Context) error {
		select {
		case <-wait.Done():
			return wait.Err()
		case <-done:
			return waitError
		}
	}
	session.close = func(context.Context) error {
		closeOnce.Do(func() {
			_ = inputReader.Close()
			_ = inputWriter.Close()
			_ = outputReader.Close()
			_ = outputWriter.Close()
			_ = errorReader.Close()
			_ = errorWriter.Close()
			<-done
			close(joined)
		})
		return nil
	}
	session.joined = func() bool {
		select {
		case <-joined:
			return true
		default:
			return false
		}
	}
	return session, joined
}
func nativeCLIUnitDriver(t *testing.T) (*Driver, *nativeCLITransfers) {
	t.Helper()
	d, e := New(nativeTransferParser{})
	if e != nil {
		t.Fatal(e)
	}
	adapter, e := newNativeCLITransfers(nativeCLIUnitOptions(t))
	if e != nil {
		t.Fatal(e)
	}
	d.nativeCLI = adapter
	adapter.discover = func(context.Context, model.Config) ([]FormatInfo, error) {
		return []FormatInfo{{Name: "CSVWithNames", Input: true, Output: true}, {Name: "JSONEachRow", Input: true, Output: true}}, nil
	}
	return d, adapter
}
func TestNativeCLIRawImportStreamsCompressedArtifactAndRequiresFullEOF(t *testing.T) {
	for _, encoding := range []string{"identity", "gzip", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			d, adapter := nativeCLIUnitDriver(t)
			payload := []byte("n,amount\n1,999999999999.999999\n")
			var artifact bytes.Buffer
			switch encoding {
			case "identity":
				artifact.Write(payload)
			case "gzip":
				w := gzip.NewWriter(&artifact)
				_, _ = w.Write(payload)
				if e := w.Close(); e != nil {
					t.Fatal(e)
				}
			case "zstd":
				w, e := zstd.NewWriter(&artifact, zstd.WithEncoderConcurrency(1))
				if e != nil {
					t.Fatal(e)
				}
				_, _ = w.Write(payload)
				if e = w.Close(); e != nil {
					t.Fatal(e)
				}
			}
			var received bytes.Buffer
			var joined chan struct{}
			adapter.kill = func(model.Config, string) { t.Error("successful import killed a query") }
			adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
				if sql != "INSERT INTO `db``name`.`table``name` (`n`,`amount`) FORMAT CSVWithNames\n" || id != "owned-query" {
					t.Error(sql, id)
				}
				session, done := nativeCLIUnitSession(ctx, nil, &received, nil)
				joined = done
				return session, nil
			}
			result, e := d.RawImport(context.Background(), nativeCLIUnitConfig(), RawImportRequest{Database: "db`name", Table: "table`name", Columns: []string{"n", "amount"}, Options: RawOptions{Format: "csvwithnames", InputEncoding: encoding, QueryID: "owned-query"}}, io.NopCloser(bytes.NewReader(artifact.Bytes())))
			if e != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(artifact.Len()) || !bytes.Equal(received.Bytes(), payload) {
				t.Fatal(result, e, received.String())
			}
			select {
			case <-joined:
			default:
				t.Fatal("import returned without joining original owner")
			}
		})
	}
}
func TestNativeCLIRawExportUsesQualifiedDirectionAndArtifactCompression(t *testing.T) {
	d, adapter := nativeCLIUnitDriver(t)
	payload := []byte("n,amount\n1,-999999999999.999999\n")
	var received bytes.Buffer
	var joined chan struct{}
	adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
		if !strings.Contains(sql, "FORMAT CSVWithNames") {
			t.Error(sql)
		}
		session, done := nativeCLIUnitSession(ctx, payload, &received, nil)
		joined = done
		return session, nil
	}
	var artifact bytes.Buffer
	result, e := d.RawExport(context.Background(), nativeCLIUnitConfig(), RawExportRequest{Statement: "SELECT transfer_fixture", Options: RawOptions{Format: "CSVWithNames", OutputEncoding: "gzip"}}, &artifact)
	if e != nil || result.Completion == "" || result.Bytes == nil || *result.Bytes != uint64(artifact.Len()) {
		t.Fatal(result, e)
	}
	reader, e := gzip.NewReader(bytes.NewReader(artifact.Bytes()))
	if e != nil {
		t.Fatal(e)
	}
	decoded, e := io.ReadAll(reader)
	if e != nil || !bytes.Equal(decoded, payload) {
		t.Fatal(string(decoded), e)
	}
	_ = reader.Close()
	select {
	case <-joined:
	default:
		t.Fatal("export returned without original owner")
	}
}

type nativeCLIBlockedInput struct {
	closed chan struct{}
	once   sync.Once
	closes atomic.Int32
}

func (b *nativeCLIBlockedInput) Read([]byte) (int, error) { <-b.closed; return 0, io.ErrClosedPipe }
func (b *nativeCLIBlockedInput) Close() error {
	b.once.Do(func() { b.closes.Add(1); close(b.closed) })
	return nil
}
func TestNativeCLIExportFailureCancelsBlockedImportAndJoinsSameController(t *testing.T) {
	d, adapter := nativeCLIUnitDriver(t)
	source := &nativeCLIBlockedInput{closed: make(chan struct{})}
	var killed atomic.Int32
	adapter.kill = func(cfg model.Config, id string) {
		if id != "owned-failure" {
			t.Error(id)
		}
		killed.Add(1)
	}
	var joined atomic.Bool
	adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
		r, w := io.Pipe()
		diagR, diagW := io.Pipe()
		_ = w.CloseWithError(errors.New("synthetic child stream failure"))
		_ = diagW.Close()
		return &nativeCLITransferSession{stdin: &nativeCLIUnitDiscardCloser{}, stdout: r, stderr: diagR, wait: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, close: func(context.Context) error { _ = r.Close(); _ = diagR.Close(); joined.Store(true); return nil }, joined: joined.Load}, nil
	}
	done := make(chan error, 1)
	go func() {
		result, e := d.RawImport(context.Background(), nativeCLIUnitConfig(), RawImportRequest{Table: "t", Options: RawOptions{Format: "CSVWithNames", QueryID: "owned-failure"}}, source)
		if result.Completion != "" {
			t.Error("failed import completed")
		}
		done <- e
	}()
	select {
	case e := <-done:
		if e == nil || !joined.Load() || source.closes.Load() != 1 || killed.Load() != 1 {
			t.Fatal(e, joined.Load(), source.closes.Load(), killed.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("failure did not close blocked input and join original controller")
	}
}

type nativeCLIUnitDiscardCloser struct{}

func (*nativeCLIUnitDiscardCloser) Write(p []byte) (int, error) { return len(p), nil }
func (*nativeCLIUnitDiscardCloser) Close() error                { return nil }

func TestNativeCLIImportCorruptCompressedTailNeverCompletes(t *testing.T) {
	d, adapter := nativeCLIUnitDriver(t)
	var artifact bytes.Buffer
	w := gzip.NewWriter(&artifact)
	_, _ = w.Write([]byte("n,amount\n1,0.000001\n"))
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	corrupt := append([]byte{}, artifact.Bytes()...)
	corrupt[len(corrupt)-1] ^= 0xff
	var received bytes.Buffer
	var joined chan struct{}
	var kills atomic.Int32
	adapter.kill = func(model.Config, string) { kills.Add(1) }
	adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
		session, done := nativeCLIUnitSession(ctx, nil, &received, nil)
		joined = done
		return session, nil
	}
	result, e := d.RawImport(context.Background(), nativeCLIUnitConfig(), RawImportRequest{Table: "t", Options: RawOptions{Format: "CSVWithNames", InputEncoding: "gzip"}}, io.NopCloser(bytes.NewReader(corrupt)))
	if e == nil || result.Completion != "" || kills.Load() != 1 {
		t.Fatal("corrupt gzip completed", result, e, kills.Load())
	}
	select {
	case <-joined:
	default:
		t.Fatal("corrupt import abandoned original owner")
	}
}
func TestNativeCLIImportDecodedBudgetStopsCompressedBombBeforeCompletion(t *testing.T) {
	d, adapter := nativeCLIUnitDriver(t)
	adapter.options.MaxDecodedBytes = 8
	var artifact bytes.Buffer
	w := gzip.NewWriter(&artifact)
	_, _ = w.Write(bytes.Repeat([]byte("a"), 4096))
	_ = w.Close()
	var received bytes.Buffer
	var kills atomic.Int32
	adapter.kill = func(model.Config, string) { kills.Add(1) }
	adapter.open = func(ctx context.Context, cfg model.Config, sql, id string, settings map[string]string, assets NativeCLIAssets) (*nativeCLITransferSession, error) {
		session, _ := nativeCLIUnitSession(ctx, nil, &received, nil)
		return session, nil
	}
	result, e := d.RawImport(context.Background(), nativeCLIUnitConfig(), RawImportRequest{Table: "t", Options: RawOptions{Format: "CSVWithNames", InputEncoding: "gzip"}}, io.NopCloser(bytes.NewReader(artifact.Bytes())))
	if e == nil || result.Completion != "" || received.Len() > 8 || kills.Load() != 1 {
		t.Fatal("decoded limit bypassed", result, e, received.Len(), kills.Load())
	}
}

func TestNativeCLINativeCodecQualificationCannotAuthorizeCLICompression(t *testing.T) {
	d, adapter := nativeCLIUnitDriver(t)
	d.nativeFiles = &NativeFileTransferOptions{}
	adapter.discover = func(context.Context, model.Config) ([]FormatInfo, error) {
		return []FormatInfo{{Name: "Native", Input: true, Output: true}, {Name: "CSVWithNames", Input: true, Output: true}}, nil
	}
	called := false
	adapter.open = func(context.Context, model.Config, string, string, map[string]string, NativeCLIAssets) (*nativeCLITransferSession, error) {
		called = true
		return nil, errors.New("unqualified CLI must never start")
	}
	caps := d.nativeCLICapabilities(nativeCLIUnitConfig(), []FormatInfo{{Name: "Native", Input: true, Output: true}})
	if len(caps.FileFormats) != 1 || caps.FileFormats[0].InputEncodings[0] != "identity" {
		t.Fatal("optimized Native codec lost its separate identity qualification", caps)
	}
	var artifact bytes.Buffer
	result, e := d.RawExport(context.Background(), nativeCLIUnitConfig(), RawExportRequest{Statement: "SELECT transfer_fixture", Options: RawOptions{Format: "Native", OutputEncoding: "gzip"}}, &artifact)
	if e == nil || called || artifact.Len() != 0 || result.Completion != "" {
		t.Fatal("codec qualification leaked into unqualified CLI route", result, e, called)
	}
}
