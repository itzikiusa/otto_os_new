package clickhouse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const framedCopyBytes = 64 * 1024

// The upstream JSONEachPacketBase64 writer emits packet, then its named payload.
// Decode payload strings incrementally: a single server block/row can itself be
// huge, so unmarshalling the whole packet into a string is not bounded streaming.
func copyFramedHTTP(ctx context.Context, src io.Reader, dst io.Writer, format, tag string) (RawResult, error) {
	r := bufio.NewReaderSize(src, 32*1024)
	result := RawResult{}
	count := uint64(0)
	writer := rawCountWriter{ctx: ctx, dst: dst, count: &count}
	var output io.Writer = &writer
	var buffer []byte
	if dst == io.Discard {
		buffer = make([]byte, framedCopyBytes)
	} else {
		// The base64 decoder returns small fragments even with a large copy
		// buffer. ReadFrom accumulates into one bounded destination window.
		output = bufio.NewWriterSize(&writer, framedCopyBytes)
	}
	lastProgress, final := false, false
	for {
		if e := ctx.Err(); e != nil {
			return result, e
		}
		c, e := frameNonspace(r)
		if e == io.EOF {
			if !lastProgress || !final {
				return result, fmt.Errorf("clickhouse: framed HTTP lacks verified final progress")
			}
			result.Bytes = &count
			result.Completion = "framed-final-progress"
			return result, nil
		}
		if e != nil {
			return result, e
		}
		if final {
			return result, fmt.Errorf("clickhouse: packet follows terminal framed progress")
		}
		if c != '{' {
			return result, fmt.Errorf("clickhouse: invalid framed packet")
		}
		key, e := frameString(r)
		if e != nil || key != "packet" {
			return result, fmt.Errorf("clickhouse: missing framed packet kind")
		}
		if e = frameExpect(r, ':'); e != nil {
			return result, e
		}
		kind, e := frameString(r)
		if e != nil {
			return result, e
		}
		if e = frameExpect(r, ','); e != nil {
			return result, e
		}
		key, e = frameString(r)
		if e != nil {
			return result, e
		}
		if e = frameExpect(r, ':'); e != nil {
			return result, e
		}
		lastProgress = false
		switch kind {
		case "data", "totals", "extremes":
			if key != "data" {
				return result, fmt.Errorf("clickhouse: framed data field missing")
			}
			if e = frameExpect(r, '"'); e != nil {
				return result, e
			}
			target := output
			compact := strings.HasPrefix(format, "JSONCompactEachRow") || strings.HasPrefix(format, "JSONCompactStringsEachRow")
			if compact && kind != "data" {
				target = io.Discard
			}
			quoted := &frameBase64Reader{reader: r}
			buffered, batch := target.(*bufio.Writer)
			if batch {
				quoted.ctx = ctx
			}
			_, copyErr := io.CopyBuffer(target, base64.NewDecoder(base64.StdEncoding.Strict(), quoted), buffer)
			if batch {
				// Preserve a decoded prefix on read failure, and surface any
				// destination failure before considering terminal progress.
				if flushErr := buffered.Flush(); flushErr != nil {
					return result, flushErr
				}
			}
			if copyErr != nil {
				return result, copyErr
			}
			if !quoted.done {
				return result, io.ErrUnexpectedEOF
			}
		case "progress", "log", "profile_events", "exception":
			if key != kind {
				return result, fmt.Errorf("clickhouse: framed auxiliary field mismatch")
			}
			raw, e := frameControl(r)
			if e != nil {
				return result, e
			}
			if kind == "exception" {
				return result, fmt.Errorf("clickhouse: framed upstream exception: %s", raw)
			}
			if kind == "progress" {
				var counters map[string]json.RawMessage
				if e = json.Unmarshal(raw, &counters); e != nil {
					return result, e
				}
				if counters == nil {
					return result, fmt.Errorf("clickhouse: invalid framed progress")
				}
				finalFields := false
				for _, name := range []string{"result_rows", "result_bytes", "memory_usage"} {
					value, present := counters[name]
					if !present {
						continue
					}
					n, e := frameCounter(value)
					if e != nil {
						return result, e
					}
					finalFields = true
					if name == "result_rows" {
						result.Rows = &n
					}
				}
				lastProgress = true
				// Minimal upstream progress omits zero counters. A verified exception-tag
				// HTTP stream also proves clean completion when every final counter is0.
				final = finalFields
				if !final && validRawTag(tag) {
					// Only latch this at EOF; another intermediate packet may still follow.
					result.Completion = "tagged-zero-progress-pending"
				}
			}
		default:
			return result, fmt.Errorf("clickhouse: unknown framed packet kind")
		}
		if e = frameExpect(r, '}'); e != nil {
			return result, e
		}
		if lastProgress && !final && result.Completion == "tagged-zero-progress-pending" {
			// A zero-result marker shares its schema with intermediate progress. Look
			// ahead only for EOF, never upgrading an earlier packet to terminal status.
			c, e := frameNonspace(r)
			if e == io.EOF {
				countCopy := count
				result.Bytes = &countCopy
				result.Completion = "framed-final-progress"
				return result, nil
			}
			if e != nil {
				return result, e
			}
			if e = r.UnreadByte(); e != nil {
				return result, e
			}
			_ = c
			result.Completion = ""
		}
	}
}
func validRawTag(tag string) bool {
	if len(tag) != 16 {
		return false
	}
	for _, c := range tag {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

type rawCountWriter struct {
	ctx   context.Context
	dst   io.Writer
	count *uint64
}

func (w *rawCountWriter) Write(p []byte) (int, error) {
	if e := w.ctx.Err(); e != nil {
		return 0, e
	}
	n, e := w.dst.Write(p)
	*w.count += uint64(n)
	if e == nil && n != len(p) {
		e = io.ErrShortWrite
	}
	return n, e
}
func frameNonspace(r *bufio.Reader) (byte, error) {
	for {
		c, e := r.ReadByte()
		if e != nil {
			return 0, e
		}
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return c, nil
		}
	}
}
func frameExpect(r *bufio.Reader, want byte) error {
	c, e := frameNonspace(r)
	if e != nil {
		return e
	}
	if c != want {
		return fmt.Errorf("clickhouse: malformed framed JSON delimiter")
	}
	return nil
}
func frameString(r *bufio.Reader) (string, error) {
	if e := frameExpect(r, '"'); e != nil {
		return "", e
	}
	raw := []byte{'"'}
	escaped := false
	for len(raw) <= 4096 {
		c, e := r.ReadByte()
		if e != nil {
			return "", io.ErrUnexpectedEOF
		}
		raw = append(raw, c)
		if c == '"' && !escaped {
			var s string
			e = json.Unmarshal(raw, &s)
			return s, e
		}
		if c == '\\' && !escaped {
			escaped = true
		} else {
			escaped = false
		}
	}
	return "", fmt.Errorf("clickhouse: oversized framed field name")
}
func frameControl(r *bufio.Reader) (json.RawMessage, error) {
	c, e := frameNonspace(r)
	if e != nil {
		return nil, e
	}
	raw := []byte{c}
	depth := 0
	quoted := c == '"'
	escaped := false
	if c == '{' || c == '[' {
		depth = 1
	} else if !quoted {
		return nil, fmt.Errorf("clickhouse: invalid framed auxiliary value")
	}
	for len(raw) <= 64*1024 {
		c, e = r.ReadByte()
		if e != nil {
			return nil, io.ErrUnexpectedEOF
		}
		raw = append(raw, c)
		if quoted {
			if c == '"' && !escaped {
				quoted = false
				if depth == 0 {
					break
				}
			}
			if c == '\\' && !escaped {
				escaped = true
			} else {
				escaped = false
			}
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
		if depth == 0 {
			break
		}
	}
	if len(raw) > 64*1024 || !json.Valid(raw) {
		return nil, fmt.Errorf("clickhouse: invalid or oversized framed auxiliary metadata")
	}
	return raw, nil
}
func frameCounter(raw json.RawMessage) (uint64, error) {
	var s string
	if len(raw) > 0 && raw[0] == '"' {
		if e := json.Unmarshal(raw, &s); e != nil {
			return 0, e
		}
	} else {
		s = string(raw)
	}
	n, e := strconv.ParseUint(s, 10, 64)
	if e != nil {
		return 0, fmt.Errorf("clickhouse: invalid framed counter")
	}
	return n, nil
}

type frameBase64Reader struct {
	ctx     context.Context
	reader  *bufio.Reader
	pending []byte
	done    bool
}

func (r *frameBase64Reader) Read(p []byte) (int, error) {
	if r.ctx != nil {
		if e := r.ctx.Err(); e != nil {
			return 0, e
		}
	}
	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if r.done {
		return 0, io.EOF
	}
	part, e := r.reader.ReadSlice('"')
	if e == nil {
		r.done = true
		part = part[:len(part)-1]
	} else if e != bufio.ErrBufferFull {
		return 0, io.ErrUnexpectedEOF
	}
	// Upstream writes base64 bytes directly, never JSON escape sequences.
	if bytes.ContainsAny(part, "\\\r\n") {
		return 0, fmt.Errorf("clickhouse: invalid framed base64 payload")
	}
	n := copy(p, part)
	r.pending = part[n:]
	if n == 0 && r.done {
		return 0, io.EOF
	}
	return n, nil
}
