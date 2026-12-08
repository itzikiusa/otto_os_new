// Package workspaceedit applies an IDE rename's edits to a single authorized snapshot.
package workspaceedit

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

const Operation = "apply_workspace_text_edits"

type edit struct {
	StartLine uint32 `json:"start_line"`
	StartCol  uint32 `json:"start_col"`
	EndLine   uint32 `json:"end_line"`
	EndCol    uint32 `json:"end_col"`
	NewText   string `json:"new_text"`
}

type result struct {
	Status  string  `json:"status"`
	Content *string `json:"content,omitempty"`
}

// Handle takes text and ranges only. It has no path, target, or write authority.
func Handle(input json.RawMessage) (any, error) {
	var request struct {
		Content *string `json:"content"`
		Edits   []edit  `json:"edits"`
	}
	if err := json.Unmarshal(input, &request); err != nil {
		return nil, err
	}
	if request.Content == nil {
		return nil, errors.New("workspace edit requires content")
	}
	content, valid := apply(*request.Content, request.Edits)
	if !valid {
		return result{Status: "invalid"}, nil
	}
	return result{Status: "applied", Content: &content}, nil
}

type span struct {
	start, end int
	text       string
}

type endpoint struct {
	line, col uint32
	offset    *int
}

// Endpoints are ordered in document order, so the cursor traverses the
// shared original once even when there are many ranges on the same line.
type cursor struct {
	offset    int
	line, col uint32
}

func (c *cursor) seek(text string, next endpoint) int {
	for c.offset < len(text) && (c.line < next.line || c.col < next.col) {
		ch, width := utf8.DecodeRuneInString(text[c.offset:])
		if ch == '\r' || ch == '\n' {
			if c.line == next.line {
				break // Clamp to the byte before the terminator.
			}
			if ch == '\r' && c.offset+1 < len(text) && text[c.offset+1] == '\n' {
				width++
			}
			c.offset += width
			c.line++
			c.col = 1
			continue
		}
		units := uint32(1)
		if ch > 0xffff {
			units = 2
		}
		if c.line == next.line && next.col < c.col+units {
			break // Mid-surrogate positions clamp to the start of the rune.
		}
		c.offset += width
		c.col += units
	}
	return c.offset
}

func apply(original string, edits []edit) (string, bool) {
	if len(edits) == 0 {
		return "", false
	}
	spans := make([]span, len(edits))
	points := make([]endpoint, 0, 2*len(edits))
	for i, edit := range edits {
		spans[i].text = edit.NewText
		points = append(points,
			endpoint{max(1, edit.StartLine), max(1, edit.StartCol), &spans[i].start},
			endpoint{max(1, edit.EndLine), max(1, edit.EndCol), &spans[i].end},
		)
	}
	sort.Slice(points, func(i, j int) bool {
		left, right := points[i], points[j]
		return left.line < right.line || (left.line == right.line && left.col < right.col)
	})
	c := cursor{line: 1, col: 1}
	for _, point := range points {
		*point.offset = c.seek(original, point)
	}
	sort.SliceStable(spans, func(i, j int) bool {
		left, right := spans[i], spans[j]
		return left.start < right.start || (left.start == right.start && left.end < right.end)
	})
	size := len(original)
	last := 0
	for _, span := range spans {
		if span.start > span.end || last > span.start {
			return "", false
		}
		size += len(span.text) - (span.end - span.start)
		last = span.end
	}
	var out strings.Builder
	out.Grow(size)
	last = 0
	for _, span := range spans {
		out.WriteString(original[last:span.start])
		out.WriteString(span.text)
		last = span.end
	}
	out.WriteString(original[last:])
	return out.String(), true
}
