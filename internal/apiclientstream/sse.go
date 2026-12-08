// Package apiclientstream owns the source API-client long-lived relay.
package apiclientstream

import (
	"bytes"
	"otto/internal/rustutf8"
	"strings"
)

type event struct {
	Type  string `json:"type"`
	Event string `json:"event"`
	Data  string `json:"data"`
	ID    string `json:"id"`
}

// Raw bytes remain undecoded until a whole block, preserving split UTF-8.
// scanned makes each unfinished event linear across arbitrarily small chunks.
type sseFramer struct {
	buf     []byte
	scanned int
}

func (f *sseFramer) pending() int { return len(f.buf) }
func (f *sseFramer) push(raw []byte) []string {
	fold := len(f.buf)
	if fold > 0 && f.buf[fold-1] == '\r' {
		fold--
	}
	tail := append([]byte(nil), f.buf[fold:]...)
	tail = append(tail, raw...)
	f.buf = f.buf[:fold]
	for i, b := range tail {
		if b == '\r' && i+1 < len(tail) && tail[i+1] == '\n' {
			continue
		}
		f.buf = append(f.buf, b)
	}
	from := max(0, min(f.scanned, fold)-1)
	start := 0
	var out []string
	for {
		rel := bytes.Index(f.buf[from:], []byte("\n\n"))
		if rel < 0 {
			break
		}
		end := from + rel + 2
		out = append(out, rustutf8.Lossy(f.buf[start:end]))
		start = end
		from = end
	}
	if start > 0 {
		copy(f.buf, f.buf[start:])
		f.buf = f.buf[:len(f.buf)-start]
	}
	f.scanned = len(f.buf)
	return out
}
func parseSSEEvent(block string) *event {
	e := event{Type: "event"}
	var data []string
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		field, value, has := strings.Cut(line, ":")
		if has {
			value = strings.TrimPrefix(value, " ")
		}
		switch field {
		case "event":
			e.Event = value
		case "data":
			data = append(data, value)
		case "id":
			e.ID = value
		}
	}
	if len(data) == 0 && e.Event == "" && e.ID == "" {
		return nil
	}
	if e.Event == "" {
		e.Event = "message"
	}
	e.Data = strings.Join(data, "\n")
	return &e
}
