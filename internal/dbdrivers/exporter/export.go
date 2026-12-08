// Package exporter formats source-compatible row streams with bounded handoff.
// It never applies the interactive query row cap or authorizes destination paths.
package exporter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"otto/internal/dbdrivers/model"
	"otto/internal/redact"
	"strings"
	"sync"
)

const (
	ChunkBytes    = 64 * 1024
	ChannelChunks = 8
)

type maskContextKey struct{}

func WithMaskContext(ctx context.Context, masked bool) context.Context {
	return context.WithValue(ctx, maskContextKey{}, masked)
}

func IsMasked(ctx context.Context, w model.ExportWriter) bool {
	if mw, ok := w.(interface{ ExportMasked() bool }); ok && mw.ExportMasked() {
		return true
	}
	if ctx != nil {
		if v, ok := ctx.Value(maskContextKey{}).(bool); ok {
			return v
		}
	}
	return false
}

type DirectWriter struct {
	out    io.Writer
	masked bool
}

func NewDirectWriter(w io.Writer) *DirectWriter              { return &DirectWriter{out: w} }
func (w *DirectWriter) WithMasked(masked bool) *DirectWriter { w.masked = masked; return w }
func (w *DirectWriter) ExportMasked() bool                   { return w.masked }
func (w *DirectWriter) Write(p []byte) (int, error)          { return w.out.Write(p) }
func (w *DirectWriter) Pace(context.Context) error           { return nil }
func (w *DirectWriter) Close() error {
	if f, ok := w.out.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

type ChannelWriter struct {
	mu     sync.Mutex
	ctx    context.Context
	out    chan []byte
	buf    []byte
	closed bool
	masked bool
}

func NewChannelWriter(ctx context.Context) (*ChannelWriter, <-chan []byte) {
	w := &ChannelWriter{ctx: ctx, out: make(chan []byte, ChannelChunks), buf: make([]byte, 0, ChunkBytes)}
	return w, w.out
}
func (w *ChannelWriter) WithMasked(masked bool) *ChannelWriter { w.masked = masked; return w }
func (w *ChannelWriter) ExportMasked() bool                    { return w.masked }
func (w *ChannelWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	w.buf = append(w.buf, p...)
	return len(p), nil
}
func (w *ChannelWriter) send(ctx context.Context) error {
	if len(w.buf) == 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.ctx.Done():
		return w.ctx.Err()
	case w.out <- w.buf:
		w.buf = make([]byte, 0, ChunkBytes)
		return nil
	}
}
func (w *ChannelWriter) Pace(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return io.ErrClosedPipe
	}
	if len(w.buf) < ChunkBytes {
		return nil
	}
	return w.send(ctx)
}
func (w *ChannelWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	defer func() { w.closed = true; close(w.out) }()
	return w.send(w.ctx)
}

type Sink struct {
	out          model.ExportWriter
	format       model.ExportFormat
	columns      []string
	counts       model.ExportCounts
	started, any bool
	masked       bool
}

func NewSink(w model.ExportWriter, f model.ExportFormat) *Sink {
	masked := false
	if mw, ok := w.(interface{ ExportMasked() bool }); ok {
		masked = mw.ExportMasked()
	}
	return &Sink{out: w, format: f, masked: masked}
}
func (s *Sink) write(p []byte) error {
	for len(p) > 0 {
		n, e := s.out.Write(p)
		if n < 0 || n > len(p) {
			return io.ErrShortWrite
		}
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		s.counts.Bytes += uint64(n)
		p = p[n:]
	}
	return nil
}
func (s *Sink) Header(columns []model.Column) error {
	s.columns = make([]string, len(columns))
	for i, c := range columns {
		s.columns[i] = c.Name
	}
	if s.format == model.CSVWithNames || s.format == model.TSVWithNames {
		return s.line(s.columns, false)
	}
	return nil
}
func (s *Sink) line(cells []string, guard bool) error {
	delimiter := ","
	if s.format == model.TSV || s.format == model.TSVWithNames {
		delimiter = "\t"
	}
	out := make([]string, len(cells))
	for i, c := range cells {
		if guard && (strings.HasPrefix(c, "=") || strings.HasPrefix(c, "@")) {
			c = "'" + c
		}
		if delimiter == "," {
			if strings.ContainsAny(c, ",\"\n\r") {
				c = "\"" + strings.ReplaceAll(c, "\"", "\"\"") + "\""
			}
		} else {
			c = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(c)
		}
		out[i] = c
	}
	return s.write([]byte(strings.Join(out, delimiter) + "\n"))
}
func compact(v any) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if e := encoder.Encode(v); e != nil {
		return nil, e
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}
func (s *Sink) Row(row []any) error {
	if s.masked {
		masked := make([]any, len(row))
		for i, v := range row {
			masked[i] = redact.RedactJSON(v).Value
		}
		row = masked
	}
	switch s.format {
	case model.CSV, model.CSVWithNames, model.TSV, model.TSVWithNames:
		cells := make([]string, len(row))
		for i, v := range row {
			if v == nil {
				continue
			}
			if text, ok := v.(string); ok {
				if strings.HasPrefix(text, "=") || strings.HasPrefix(text, "@") {
					text = "'" + text
				}
				cells[i] = text
			} else {
				b, e := compact(v)
				if e != nil {
					return e
				}
				cells[i] = string(b)
			}
		}
		if e := s.line(cells, false); e != nil {
			return e
		}
	case model.JSON, model.NDJSON:
		object := make(map[string]any, len(s.columns))
		for i, k := range s.columns {
			var v any
			if i < len(row) {
				v = row[i]
			}
			object[k] = v
		}
		data, e := compact(object)
		if e != nil {
			return e
		}
		if s.format == model.JSON {
			if !s.started {
				if e = s.write([]byte{'['}); e != nil {
					return e
				}
				s.started = true
			}
			if s.any {
				data = append([]byte{','}, data...)
			}
			if e = s.write(data); e != nil {
				return e
			}
			s.any = true
		} else {
			if e = s.write(append(data, '\n')); e != nil {
				return e
			}
		}
	default:
		return fmt.Errorf("unsupported export format %q", s.format)
	}
	s.counts.Rows++
	return nil
}
func (s *Sink) Raw(p []byte) error             { return s.write(p) }
func (s *Sink) AddRows(n uint64)               { s.counts.Rows += n }
func (s *Sink) Pace(ctx context.Context) error { return s.out.Pace(ctx) }
func (s *Sink) closeContainer() error {
	if s.format == model.JSON {
		if !s.started {
			if e := s.write([]byte{'['}); e != nil {
				return e
			}
			s.started = true
		}
		return s.write([]byte{']'})
	}
	return nil
}
func (s *Sink) Finish(ctx context.Context) (model.ExportCounts, error) {
	if e := s.closeContainer(); e != nil {
		return model.ExportCounts{}, e
	}
	if e := s.out.Close(); e != nil {
		return model.ExportCounts{}, e
	}
	return s.counts, nil
}

// WriteBuffered is only for source's bounded fallback (not native streaming).
// Caller owns Close, so the final short channel chunk is handed off by defaults.
func WriteBuffered(ctx context.Context, w model.ExportWriter, f model.ExportFormat, r model.QueryResult) (model.ExportCounts, error) {
	s := NewSink(w, f)
	if e := s.Header(r.Columns); e != nil {
		return model.ExportCounts{}, e
	}
	for _, row := range r.Rows {
		if e := s.Row(row); e != nil {
			return model.ExportCounts{}, e
		}
		if e := s.Pace(ctx); e != nil {
			return model.ExportCounts{}, e
		}
	}
	if e := s.closeContainer(); e != nil {
		return model.ExportCounts{}, e
	}
	if e := s.Pace(ctx); e != nil {
		return model.ExportCounts{}, e
	}
	return s.counts, nil
}
func DrainToWriter(ctx context.Context, out io.Writer, ch <-chan []byte) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case p, ok := <-ch:
			if !ok {
				if f, ok := out.(interface{ Flush() error }); ok {
					return f.Flush()
				}
				return nil
			}
			for len(p) > 0 {
				n, e := out.Write(p)
				if e != nil {
					return e
				}
				if n <= 0 || n > len(p) {
					return io.ErrShortWrite
				}
				p = p[n:]
			}
		}
	}
}

// ExportToPath retains late producer failures and prioritizes destination IO
// errors over their resulting canceled/broken-pipe producer errors.
func ExportToPath(ctx context.Context, owner model.Driver, cfg model.Config, statement string, node *string, f model.ExportFormat, maxRows *uint64, dest string) (model.ExportCounts, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w, ch := NewChannelWriter(ctx)
	if IsMasked(ctx, nil) {
		w.WithMasked(true)
	}
	written := make(chan error, 1)
	go func() {
		file, e := os.Create(dest)
		if e != nil {
			cancel()
			written <- e
			return
		}
		e = DrainToWriter(ctx, file, ch)
		closeErr := file.Close()
		if e == nil {
			e = closeErr
		}
		if e != nil {
			cancel()
		}
		written <- e
	}()
	counts, exportErr := owner.ExportToWriter(ctx, cfg, statement, node, f, maxRows, w)
	closeErr := w.Close()
	fileErr := <-written
	if fileErr != nil {
		return model.ExportCounts{}, fmt.Errorf("write export file: %w", fileErr)
	}
	if exportErr != nil {
		return model.ExportCounts{}, exportErr
	}
	if closeErr != nil {
		return model.ExportCounts{}, closeErr
	}
	return counts, nil
}
