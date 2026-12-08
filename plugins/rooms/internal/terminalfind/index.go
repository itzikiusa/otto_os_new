// Package terminalfind indexes a single authorized snapshot in worker memory.
package terminalfind

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	MaxBytes   = 1024 * 1024
	MaxLines   = 10000
	maxQuery   = 256
	maxMatches = 200
)

type Match struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

type line struct {
	text   string
	folded string
}

type Index struct {
	lines []line
}

func New(data []byte) (*Index, error) {
	if len(data) == 0 || len(data) > MaxBytes || !utf8.Valid(data) {
		return nil, errors.New("invalid terminal snapshot")
	}
	lineCount := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		lineCount++
	}
	if lineCount > MaxLines {
		return nil, errors.New("invalid terminal line count")
	}
	index := &Index{lines: make([]line, 0, lineCount)}
	for remaining := data; len(remaining) > 0; {
		length := bytes.IndexByte(remaining, '\n') + 1
		if length == 0 {
			length = len(remaining)
		}
		text := stripANSI(remaining[:length])
		folded := make([]byte, len(text))
		for i, c := range text {
			folded[i] = lowerASCII(c)
		}
		index.lines = append(index.lines, line{text: string(text), folded: string(folded)})
		remaining = remaining[length:]
	}
	return index, nil
}

func (index *Index) LineCount() int {
	return len(index.lines)
}

func (index *Index) Search(query string) ([]Match, error) {
	if len(query) == 0 || len(query) > maxQuery {
		return nil, errors.New("invalid terminal search query")
	}
	for i := range len(query) {
		if query[i] >= utf8.RuneSelf {
			return nil, errors.New("non-ASCII terminal search query")
		}
	}
	needle := strings.ToLower(query)
	matches := make([]Match, 0)
	for i := len(index.lines) - 1; i >= 0 && len(matches) < maxMatches; i-- {
		if strings.Contains(index.lines[i].folded, needle) {
			matches = append(matches, Match{Line: i, Text: index.lines[i].text})
		}
	}
	slices.Reverse(matches)
	return matches, nil
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// Search strips escape sequences independently per retained line, matching
// the legacy room terminal display. Newlines and other controls stay intact.
func stripANSI(input []byte) []byte {
	if bytes.IndexByte(input, 27) == -1 {
		return input
	}
	out := make([]byte, 0, len(input))
	for i := 0; i < len(input); {
		c := input[i]
		i++
		if c != 27 {
			out = append(out, c)
			continue
		}
		if i == len(input) {
			break
		}
		follower, width := utf8.DecodeRune(input[i:])
		i += width
		switch follower {
		case '[':
			for i < len(input) {
				c := input[i]
				i++
				if c >= 0x40 && c <= 0x7e {
					break
				}
			}
		case ']':
			for i < len(input) {
				c := input[i]
				i++
				if c == 7 {
					break
				}
				if c == 27 {
					if i < len(input) && input[i] == '\\' {
						i++
					}
					break
				}
			}
		}
	}
	return out
}
