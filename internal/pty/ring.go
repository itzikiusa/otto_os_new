package pty

import (
	"bytes"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"otto/internal/textutil"
	"strings"
)

const DefaultMaxLines = 10000
const DefaultMaxBytes = 2 * 1024 * 1024

type ringLine struct {
	data   []byte
	shared bool
}

// RingBuffer is externally synchronized, as in the source. Snapshots remain
// immutable when a subsequent partial line is extended or compacted.
type RingBuffer struct {
	lines                           []*ringLine
	maxLines, maxBytes, bytes, head int
	complete                        bool
}
type LineSnapshot struct{ lines [][]byte }
type SearchHit struct {
	LineIndex int    `json:"line_index"`
	Text      string `json:"text"`
}

func NewRing(maxLines, maxBytes int) *RingBuffer {
	return &RingBuffer{maxLines: maxLines, maxBytes: maxBytes, complete: true}
}
func (r *RingBuffer) Len() int { return len(r.lines) }
func (r *RingBuffer) Push(data []byte) {
	if r.maxLines <= 0 || r.maxBytes <= 0 {
		return
	}
	for len(data) > 0 {
		n := len(data)
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			n = i + 1
		}
		chunk := data[:n]
		data = data[n:]
		if !r.complete && len(r.lines) > 0 {
			line := r.lines[len(r.lines)-1]
			if len(r.lines) == 1 && r.head >= r.maxBytes {
				line.data = bytes.Clone(line.data[r.head:])
				line.shared = false
				r.head = 0
			}
			if line.shared {
				line.data = bytes.Clone(line.data)
				line.shared = false
			}
			line.data = append(line.data, chunk...)
		} else {
			r.lines = append(r.lines, &ringLine{data: bytes.Clone(chunk)})
		}
		r.bytes += len(chunk)
		r.complete = chunk[len(chunk)-1] == '\n'
		for len(r.lines) > 1 && (len(r.lines) > r.maxLines || r.bytes > r.maxBytes) {
			r.bytes -= len(r.lines[0].data) - r.head
			r.head = 0
			r.lines[0] = nil
			r.lines = r.lines[1:]
		}
		if len(r.lines) == 1 && r.bytes > r.maxBytes {
			r.head += r.bytes - r.maxBytes
			r.bytes = r.maxBytes
		}
	}
}
func (r *RingBuffer) Tail(n int) []byte {
	if n <= 0 {
		return nil
	}
	start := max(0, len(r.lines)-n)
	var out []byte
	for i := start; i < len(r.lines); i++ {
		data := r.lines[i].data
		if i == 0 {
			data = data[r.head:]
		}
		out = append(out, data...)
	}
	return out
}
func (r *RingBuffer) Lines() LineSnapshot {
	snapshot := LineSnapshot{lines: make([][]byte, len(r.lines))}
	for i, line := range r.lines {
		if i == 0 && r.head > 0 {
			snapshot.lines[i] = bytes.Clone(line.data[r.head:])
		} else {
			line.shared = true
			snapshot.lines[i] = line.data
		}
	}
	return snapshot
}
func (r *RingBuffer) Search(query string, limit int) []SearchHit {
	return SearchLines(r.Lines(), query, limit)
}
func SearchLines(snapshot LineSnapshot, query string, limit int) []SearchHit {
	hits := []SearchHit{}
	if query == "" || limit <= 0 {
		return hits
	}
	// Rust first lowercases the query using Unicode SpecialCasing, then chooses
	// ASCII-byte matching when the resulting needle is ASCII. ASCII queries must
	// not fold Unicode lookalikes in the haystack (for example Kelvin sign).
	lower := cases.Lower(language.Und)
	query = lower.String(query)
	ascii := true
	for i := 0; i < len(query); i++ {
		if query[i] >= 128 {
			ascii = false
			break
		}
	}
	for i := len(snapshot.lines) - 1; i >= 0 && len(hits) < limit; i-- {
		text := textutil.StripANSIBytes(snapshot.lines[i])
		if (ascii && containsASCIICI(text, query)) || (!ascii && strings.Contains(lower.String(text), query)) {
			hits = append(hits, SearchHit{LineIndex: i, Text: text})
		}
	}
	for i, j := 0, len(hits)-1; i < j; i, j = i+1, j-1 {
		hits[i], hits[j] = hits[j], hits[i]
	}
	return hits
}

func containsASCIICI(text, needle string) bool {
	if len(needle) > len(text) {
		return false
	}
	for start := 0; start <= len(text)-len(needle); start++ {
		match := true
		for i := 0; i < len(needle); i++ {
			value := text[start+i]
			if value >= 'A' && value <= 'Z' {
				value += 'a' - 'A'
			}
			if value != needle[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
