package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/postgres"
)

type recordedFrameWrites struct {
	parts [][]byte
	short int
}

func (r *recordedFrameWrites) Write(data []byte) (int, error) {
	r.parts = append(r.parts, bytes.Clone(data))
	if len(r.parts) == r.short {
		return len(data) - 1, nil
	}
	return len(data), nil
}

func TestPostgresExportFrameBufferPreservesWireAndLimits(t *testing.T) {
	received := &recordedFrameWrites{}
	frames := newPostgresFrameWriter(received)
	values := []any{
		[]string{"id", "value"},
		[]any{true, nil, "9007199254740992", strings.Repeat("x", 24577) + "<>&\u2028\u2029\n\xff"},
		[]string{strings.Repeat("a", postgres.MaxExportRowFrame-4)},
		[]any{int32(-7), false, ""},
	}
	for i, value := range values {
		if err := frames.write(value); err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if len(received.parts) != 2*(i+1) {
			t.Fatalf("each frame must make two writes, got %d after frame %d", len(received.parts), i)
		}
		prefix, body := received.parts[2*i], received.parts[2*i+1]
		if len(prefix) != 4 || binary.BigEndian.Uint32(prefix) != uint32(len(want)) || !bytes.Equal(body, want) {
			t.Fatalf("frame %d differs from stock JSON framing: got %d encoded bytes, want %d", i, len(body), len(want))
		}
	}
	if frames.body.Cap() > reusablePostgresFrameCapacity {
		t.Fatal("an earlier maximum frame retained a large backing array for a small row")
	}
	for _, value := range []any{
		[]string{strings.Repeat("a", postgres.MaxExportRowFrame-3)}, make(chan int),
	} {
		err, ok := frames.write(value).(core.Error)
		if !ok || err.Kind != core.PayloadTooLarge || len(received.parts) != 2*len(values) {
			t.Fatalf("invalid or oversized row wrote output or returned the wrong error: %+v", err)
		}
	}
	// A failing marshal must not be carried over to another encoding operation.
	if err := frames.write(values[0]); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresExportFrameBufferStopsOnShortWrite(t *testing.T) {
	for _, short := range []int{1, 2} {
		received := &recordedFrameWrites{short: short}
		frames := newPostgresFrameWriter(received)
		if err := frames.write([]string{"id"}); err != postgresExportChannelError() || len(received.parts) != short {
			t.Fatalf("short write %d changed transport failure/stop behavior: writes=%d err=%v", short, len(received.parts), err)
		}
	}
}

func BenchmarkPostgresExportFrameBuffer(b *testing.B) {
	for _, size := range []int{4096, 24577} {
		row := []any{int32(111), strings.Repeat("x", size)}
		payload, err := json.Marshal(row)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(strconv.Itoa(size)+"/stock", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(payload) + 4))
			socket := io.Writer(io.Discard)
			for b.Loop() {
				encoded, err := json.Marshal(row)
				if err != nil {
					b.Fatal(err)
				}
				var prefix [4]byte
				binary.BigEndian.PutUint32(prefix[:], uint32(len(encoded)))
				for _, part := range [][]byte{prefix[:], encoded} {
					if n, err := socket.Write(part); err != nil || n != len(part) {
						b.Fatal("stock writer did not complete a frame")
					}
				}
			}
		})
		b.Run(strconv.Itoa(size)+"/reused", func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(payload) + 4))
			frames := newPostgresFrameWriter(io.Discard)
			for b.Loop() {
				if err := frames.write(row); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
