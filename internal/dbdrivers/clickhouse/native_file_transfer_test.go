package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ClickHouse/ch-go/proto"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type nativeFileOwnedInput struct {
	*bytes.Reader
	closes int
}

func (r *nativeFileOwnedInput) Close() error { r.closes++; return nil }
func nativeFileDriver(t *testing.T) (*Driver, string) {
	t.Helper()
	root := t.TempDir()
	d, e := NewWithNativeFiles(nativeTransferParser{}, NativeFileTransferOptions{SpoolDirectory: root, Limits: fileLimits()})
	if e != nil {
		t.Fatal(e)
	}
	return d, root
}
func assertNativeFileSpoolEmpty(t *testing.T, root string) {
	t.Helper()
	entries, e := os.ReadDir(root)
	if e != nil || len(entries) != 0 {
		t.Fatal("owned spool retained", entries, e)
	}
}
func TestNativeFileTransferPreflightsEntireInputBeforeInsert(t *testing.T) {
	d, root := nativeFileDriver(t)
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	for _, test := range []struct {
		name string
		raw  []byte
		want string
	}{
		{"truncated-second", append(append([]byte{}, manualNativeFile()...), manualNativeFile()[:10]...), ""},
		{"changed-second-schema", append(append([]byte{}, manualNativeFile()...), bytes.Replace(manualNativeFile(), []byte("z"), []byte("q"), 1)...), "schema"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := &nativeFileOwnedInput{Reader: bytes.NewReader(test.raw)}
			out, e := d.RawImport(context.Background(), cfg, RawImportRequest{Table: "t", Options: RawOptions{Format: "Native"}}, source)
			if e == nil || strings.Contains(e.Error(), "connect") || test.want != "" && !strings.Contains(e.Error(), test.want) || out.Completion != "" {
				t.Fatal("incomplete file reached native insertion", out, e)
			}
			if source.closes != 1 {
				t.Fatal("input ownership", source.closes)
			}
			assertNativeFileSpoolEmpty(t, root)
		})
	}
}
func TestNativeFileTransferPrivatePeerExactCoefficientsAndCleanup(t *testing.T) {
	seen := make(chan int64, 2)
	address := nativeImportPeer(t, func(q proto.Query, b NativeBlock) {
		if q.ID != "file-owned" {
			t.Error(q.ID)
		}
		v := b.Columns[1].Data.(*NativeColumn).Values.(*proto.ColDecimal64)
		for _, n := range *v {
			seen <- int64(n)
		}
	}, false)
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, root := nativeFileDriver(t)
	raw := manualNativeFile()
	source := &nativeFileOwnedInput{Reader: bytes.NewReader(raw)}
	out, e := d.RawImport(context.Background(), cfg, RawImportRequest{Database: "db", Table: "t", Options: RawOptions{Format: "Native", QueryID: "file-owned"}}, source)
	if e != nil || out.Rows == nil || *out.Rows != 2 || out.Bytes == nil || *out.Bytes != uint64(len(raw)) || out.Completion != "native-end-of-stream" {
		t.Fatal(out, e)
	}
	if len(seen) != 2 || <-seen != 1 || <-seen != -1 {
		t.Fatal("coefficient changed")
	}
	if source.closes != 1 {
		t.Fatal(source.closes)
	}
	assertNativeFileSpoolEmpty(t, root)
}
func TestNativeFileTransferRejectsUnsupportedBeforeReading(t *testing.T) {
	d, root := nativeFileDriver(t)
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	for _, opts := range []RawOptions{{Format: "Parquet"}, {Format: "Native", InputEncoding: "gzip"}, {Format: "Native", Settings: map[string]string{"format_schema": "x"}}} {
		source := &nativeFileOwnedInput{Reader: bytes.NewReader(manualNativeFile())}
		if _, e := d.RawImport(context.Background(), cfg, RawImportRequest{Table: "t", Options: opts}, source); e == nil {
			t.Fatal("unsupported file accepted")
		}
		if source.Len() != len(manualNativeFile()) || source.closes != 1 {
			t.Fatal("unsupported input read or not closed")
		}
	}
	assertNativeFileSpoolEmpty(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	source := &nativeFileOwnedInput{Reader: bytes.NewReader(manualNativeFile())}
	if _, e := d.RawImport(ctx, cfg, RawImportRequest{Table: "t", Options: RawOptions{Format: "Native"}}, source); e == nil || source.Len() != len(manualNativeFile()) {
		t.Fatal("canceled source read", e)
	}
}
func TestNativeFileTransferExportPrivatePeerUsesExistingCodec(t *testing.T) {
	address, _ := nativeFixture(t, func(q proto.Query, b *proto.Buffer) {
		if strings.HasPrefix(q.Body, "SET session_timezone") {
			proto.ServerCodeEndOfStream.Encode(b)
			return
		}
		v := proto.ColDecimal64{1, -1}
		fixtureNativeRows(b, proto.Input{{Name: "amount", Data: proto.Alias(&v, "Decimal(18,6)")}}, 2)
		proto.ServerCodeEndOfStream.Encode(b)
	})
	cfg := httpFixtureConfig(t, address)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	d, _ := nativeFileDriver(t)
	var out bytes.Buffer
	result, e := d.RawExport(context.Background(), cfg, RawExportRequest{Statement: "SELECT transfer_fixture", Options: RawOptions{Format: "Native"}}, &out)
	if e != nil || result.Completion != "native-end-of-stream" || result.Bytes == nil || *result.Bytes != uint64(out.Len()) {
		t.Fatal(result, e)
	}
	dec, e := NewNativeFileDecoder(bytes.NewReader(out.Bytes()), fileLimits())
	if e != nil {
		t.Fatal(e)
	}
	block, e := dec.Next(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	v := block.Columns[0].Data.(*NativeColumn).Values.(*proto.ColDecimal64)
	if block.Rows != 2 || (*v)[0] != 1 || (*v)[1] != -1 {
		t.Fatal(block)
	}
	if _, e = dec.Next(context.Background()); e != io.EOF {
		t.Fatal(e)
	}
}

type nativeFileBlockedInput struct {
	reader  *io.PipeReader
	started chan struct{}
	once    sync.Once
	closes  atomic.Int32
}

func (b *nativeFileBlockedInput) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.started) })
	return b.reader.Read(p)
}
func (b *nativeFileBlockedInput) Close() error { b.closes.Add(1); return b.reader.Close() }
func TestNativeFileTransferCancellationJoinsBlockedUploadAndUnlinks(t *testing.T) {
	d, root := nativeFileDriver(t)
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	reader, writer := io.Pipe()
	defer writer.Close()
	input := &nativeFileBlockedInput{reader: reader, started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() {
		_, e := d.RawImport(ctx, cfg, RawImportRequest{Table: "t", Options: RawOptions{Format: "Native"}}, input)
		finished <- e
	}()
	select {
	case <-input.started:
	case <-time.After(time.Second):
		t.Fatal("upload did not enter owned read")
	}
	cancel()
	select {
	case e := <-finished:
		if e == nil {
			t.Fatal("canceled upload succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked input cancellation did not join")
	}
	if input.closes.Load() != 1 {
		t.Fatal("source close not joined exactly once", input.closes.Load())
	}
	assertNativeFileSpoolEmpty(t, root)
}
func TestNativeFileTransferLateUnsupportedTypeRefusesBeforeInsert(t *testing.T) {
	d, root := nativeFileDriver(t)
	cfg := fixtureConfig(1)
	cfg.Params["transport"] = json.RawMessage(`"native"`)
	var bad proto.Buffer
	bad.PutUVarInt(1)
	bad.PutUVarInt(1)
	bad.PutString("x")
	bad.PutString("AggregateFunction(sum, Int64)")
	source := &nativeFileOwnedInput{Reader: bytes.NewReader(append(append([]byte{}, manualNativeFile()...), bad.Buf...))}
	out, e := d.RawImport(context.Background(), cfg, RawImportRequest{Table: "t", Options: RawOptions{Format: "Native"}}, source)
	if e == nil || strings.Contains(e.Error(), "connect") || out.Completion != "" {
		t.Fatal(out, e)
	}
	assertNativeFileSpoolEmpty(t, root)
}
