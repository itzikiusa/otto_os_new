package clickhouse

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Artifact encoding wraps the extracted exact FORMAT payload, independently of
// any HTTP/framing encoding. Completion/close errors remain transfer failures.
func rawArtifactOutput(ctx context.Context, dst io.Writer, encoding string, count *uint64) (io.Writer, func() error, func(), error) {
	counted := &rawCountWriter{ctx: ctx, dst: dst, count: count}
	switch strings.ToLower(encoding) {
	case "", "identity":
		return counted, func() error { return nil }, func() {}, nil
	case "gzip":
		encoder := gzip.NewWriter(counted)
		return encoder, encoder.Close, func() { encoder.Reset(io.Discard); _ = encoder.Close() }, nil
	case "zstd":
		encoder, e := zstd.NewWriter(counted, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(128*1024))
		if e != nil {
			return nil, nil, nil, e
		}
		return encoder, encoder.Close, func() { encoder.Reset(io.Discard); _ = encoder.Close() }, nil
	default:
		return nil, nil, nil, fmt.Errorf("clickhouse: unsupported artifact output encoding")
	}
}
