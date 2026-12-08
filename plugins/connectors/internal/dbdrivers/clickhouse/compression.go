package clickhouse

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const zstdWindow = 128 * 1024
const zstdChunkDecodeCap = 64 * 1024 * 1024

// Pinned zstd-sys1.5.7 defaults ZSTD_WINDOWLOG_LIMIT_DEFAULT=27. Preserve
// that stream-window ceiling instead of klauspost's much larger default.
const zstdMaxStreamWindow = 128 * 1024 * 1024

func responseCapError() error {
	return fmt.Errorf("clickhouse: response larger than the 128 MiB interactive cap — narrow the query, add a LIMIT, or use export")
}

type compressedReads struct {
	source     io.Reader
	generation uint64
}

func (r *compressedReads) Read(p []byte) (int, error) {
	n, e := r.source.Read(p)
	if n > 0 {
		r.generation++
	}
	return n, e
}

// decodeWindows lends a reusable output window to consume. False stops without
// decoding the remainder; callers close their response and cancel tagged work.
// Exports never collect a full network chunk's decompressed expansion.
func decodeWindows(ctx context.Context, source io.Reader, encoding string, interactive bool, consume func([]byte) (bool, error)) error {
	encoding = strings.ToLower(strings.TrimSpace(encoding))
	compressed := encoding == "zstd"
	if encoding != "" && encoding != "identity" && !compressed {
		return fmt.Errorf("clickhouse: unsupported response encoding '%s'", encoding)
	}
	counted := &compressedReads{source: source}
	var reader io.Reader = source
	if compressed {
		decoder, e := zstd.NewReader(bufio.NewReaderSize(counted, 32*1024), zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxMemory(zstdMaxStreamWindow), zstd.WithDecoderMaxWindow(zstdMaxStreamWindow))
		if e != nil {
			return fmt.Errorf("clickhouse: zstd decoder: %w", e)
		}
		defer decoder.Close()
		reader = decoder
	}
	window := make([]byte, zstdWindow)
	last := uint64(0)
	expanded := 0
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		n, e := reader.Read(window)
		if n > 0 {
			if compressed && interactive {
				if counted.generation != last {
					last = counted.generation
					expanded = 0
				}
				expanded += n
				if expanded > zstdChunkDecodeCap {
					return responseCapError()
				}
			}
			keep, consumeErr := consume(window[:n])
			if consumeErr != nil {
				return consumeErr
			}
			if !keep {
				return nil
			}
		}
		if e != nil {
			if e == io.EOF {
				return nil
			}
			if compressed {
				return fmt.Errorf("clickhouse: corrupt zstd response: %w", e)
			}
			return e
		}
	}
}
