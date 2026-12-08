package exporter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"otto/internal/dbdrivers/model"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSixFormatsSourceCellsAndCounts(t *testing.T) {
	for _, c := range []struct {
		f    model.ExportFormat
		want string
	}{{model.CSV, "'=1,\"a,b\",\n"}, {model.CSVWithNames, "x,y,z\n'=1,\"a,b\",\n"}, {model.TSV, "'=1\ta,b\t\n"}, {model.TSVWithNames, "x\ty\tz\n'=1\ta,b\t\n"}, {model.JSON, `[{"x":"=1","y":"a,b","z":null}]`}, {model.NDJSON, "{\"x\":\"=1\",\"y\":\"a,b\",\"z\":null}\n"}} {
		t.Run(string(c.f), func(t *testing.T) {
			var b bytes.Buffer
			s := NewSink(NewDirectWriter(&b), c.f)
			if e := s.Header([]model.Column{{Name: "x"}, {Name: "y"}, {Name: "z"}}); e != nil {
				t.Fatal(e)
			}
			if e := s.Row([]any{"=1", "a,b", nil}); e != nil {
				t.Fatal(e)
			}
			counts, e := s.Finish(context.Background())
			if e != nil || b.String() != c.want || counts.Rows != 1 || counts.Bytes != uint64(b.Len()) {
				t.Fatal(b.String(), counts, e)
			}
		})
	}
}
func TestEmptyJSONAndMissingExtraCells(t *testing.T) {
	var b bytes.Buffer
	s := NewSink(NewDirectWriter(&b), model.JSON)
	c, e := s.Finish(context.Background())
	if e != nil || b.String() != "[]" || c.Bytes != 2 {
		t.Fatal(b.String(), c, e)
	}
	b.Reset()
	s = NewSink(NewDirectWriter(&b), model.NDJSON)
	_ = s.Header([]model.Column{{Name: "b"}, {Name: "a"}})
	_ = s.Row([]any{1})
	_, _ = s.Finish(context.Background())
	if b.String() != "{\"a\":null,\"b\":1}\n" {
		t.Fatal(b.String())
	}
}
func TestPacedWriterBackpressureAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	w, ch := NewChannelWriter(ctx)
	for i := 0; i < ChannelChunks; i++ {
		_, _ = w.Write(bytes.Repeat([]byte{'x'}, ChunkBytes))
		if e := w.Pace(ctx); e != nil {
			t.Fatal(e)
		}
	}
	_, _ = w.Write([]byte(strings.Repeat("y", ChunkBytes)))
	done := make(chan error, 1)
	go func() { done <- w.Pace(ctx) }()
	select {
	case e := <-done:
		t.Fatalf("did not backpressure %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	_ = w.Close()
	for range ch {
	}
}
func TestDirectWriteErrorNotHidden(t *testing.T) {
	s := NewSink(NewDirectWriter(failWriter{}), model.JSON)
	if e := s.Row([]any{1}); !errors.Is(e, io.ErrClosedPipe) {
		t.Fatal(e)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// Only ExportToWriter is reached by this adapter; embedding retains the full
// driver contract without supplying irrelevant fake methods in production.
type exportDriver struct {
	model.Driver
	run func(context.Context, model.ExportWriter) (model.ExportCounts, error)
}

func (d exportDriver) ExportToWriter(ctx context.Context, _ model.Config, _ string, _ *string, _ model.ExportFormat, _ *uint64, w model.ExportWriter) (model.ExportCounts, error) {
	return d.run(ctx, w)
}
func TestExportPathRetainsLateProducerFailureAndWrittenBytes(t *testing.T) {
	late := errors.New("native cursor failed after final row")
	owner := exportDriver{run: func(ctx context.Context, w model.ExportWriter) (model.ExportCounts, error) {
		s := NewSink(w, model.NDJSON)
		_ = s.Header([]model.Column{{Name: "x"}})
		if e := s.Row([]any{1}); e != nil {
			return model.ExportCounts{}, e
		}
		_, e := s.Finish(ctx)
		if e != nil {
			return model.ExportCounts{}, e
		}
		return model.ExportCounts{Rows: 1, Bytes: 8}, late
	}}
	dest := filepath.Join(t.TempDir(), "rows.ndjson")
	_, e := ExportToPath(context.Background(), owner, model.Config{}, "query", nil, model.NDJSON, nil, dest)
	if !errors.Is(e, late) {
		t.Fatal(e)
	}
	b, e := os.ReadFile(dest)
	if e != nil || string(b) != "{\"x\":1}\n" {
		t.Fatal(string(b), e)
	}
}
func TestExportPathDestinationFailureWinsInducedCancellation(t *testing.T) {
	owner := exportDriver{run: func(ctx context.Context, w model.ExportWriter) (model.ExportCounts, error) {
		<-ctx.Done()
		return model.ExportCounts{}, ctx.Err()
	}}
	_, e := ExportToPath(context.Background(), owner, model.Config{}, "query", nil, model.JSON, nil, filepath.Join(t.TempDir(), "missing", "file"))
	var pathErr *os.PathError
	if !errors.As(e, &pathErr) || errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

type flushingShortWriter struct {
	bytes.Buffer
	flushes int
	closed  bool
}

func (w *flushingShortWriter) Write(p []byte) (int, error) {
	if len(p) > 2 {
		p = p[:2]
	}
	return w.Buffer.Write(p)
}
func (w *flushingShortWriter) Flush() error { w.flushes++; return nil }
func (w *flushingShortWriter) Close() error { w.closed = true; return nil }
func TestShortWritesDrainAndDirectFlushDoNotTakeOwnership(t *testing.T) {
	out := &flushingShortWriter{}
	s := NewSink(NewDirectWriter(out), model.JSON)
	_ = s.Header([]model.Column{{Name: "x"}})
	if e := s.Row([]any{1}); e != nil {
		t.Fatal(e)
	}
	_, e := s.Finish(context.Background())
	if e != nil || out.String() != "[{\"x\":1}]" || out.flushes != 1 || out.closed {
		t.Fatal(out, e)
	}
	out.Reset()
	ch := make(chan []byte, 1)
	ch <- []byte("abcdef")
	close(ch)
	if e := DrainToWriter(context.Background(), out, ch); e != nil || out.String() != "abcdef" || out.flushes != 2 || out.closed {
		t.Fatal(out, e)
	}
}
