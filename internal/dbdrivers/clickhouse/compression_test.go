package clickhouse

import (
	"bytes"
	"context"
	"github.com/klauspost/compress/zstd"
	"io"
	"strings"
	"testing"
)

func compressedFixture(t *testing.T, megabytes int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	encoder, e := zstd.NewWriter(&buffer, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest))
	if e != nil {
		t.Fatal(e)
	}
	megabyte := bytes.Repeat([]byte{'x'}, 1024*1024)
	for i := 0; i < megabytes; i++ {
		if _, e = encoder.Write(megabyte); e != nil {
			t.Fatal(e)
		}
	}
	if e = encoder.Close(); e != nil {
		t.Fatal(e)
	}
	return buffer.Bytes()
}
func TestSourceExportZstdExpansionUsesBoundedWindows(t *testing.T) {
	compressed := compressedFixture(t, 70)
	total := 0
	e := decodeWindows(context.Background(), bytes.NewReader(compressed), "zstd", false, func(window []byte) (bool, error) {
		if len(window) > 128*1024 {
			t.Fatal("unbounded expansion window", len(window))
		}
		total += len(window)
		return true, nil
	})
	if e != nil || total != 70*1024*1024 {
		t.Fatal(total, e)
	}
	if e = decodeWindows(context.Background(), bytes.NewReader(compressed), "zstd", true, func([]byte) (bool, error) { return true, nil }); e == nil {
		t.Fatal("interactive single-chunk expansion cap bypassed")
	}
}

type fragmentedReader struct{ data []byte }

func (r *fragmentedReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := min(len(p), min(7, len(r.data)))
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}
func TestCompressedFragmentationCorruptionAndEarlyStop(t *testing.T) {
	compressed := compressedFixture(t, 1)
	total := 0
	e := decodeWindows(context.Background(), &fragmentedReader{compressed}, "ZSTD", false, func(window []byte) (bool, error) { total += len(window); return true, nil })
	if e != nil || total != 1024*1024 {
		t.Fatal(total, e)
	}
	e = decodeWindows(context.Background(), bytes.NewReader(compressed[:len(compressed)-3]), "zstd", false, func([]byte) (bool, error) { return true, nil })
	if e == nil {
		t.Fatal("truncated compressed stream accepted")
	}
	calls := 0
	e = decodeWindows(context.Background(), bytes.NewReader(compressed), "zstd", false, func([]byte) (bool, error) { calls++; return false, nil })
	if e != nil || calls != 1 {
		t.Fatal(calls, e)
	}
	if e = decodeWindows(context.Background(), strings.NewReader("x"), "gzip", false, func([]byte) (bool, error) { return true, nil }); e == nil || !strings.Contains(e.Error(), "unsupported response encoding") {
		t.Fatal(e)
	}
}
