// Package serdejson preserves the source strict JSON value rules.
package serdejson

import (
	"encoding/json"
	"fmt"
	"runtime"
	"unicode/utf8"
)

type Category uint8

const (
	Syntax Category = iota
	Data
)

type Error struct {
	Category      Category
	Message, Path string
	Line, Column  int
}

func (e *Error) Error() string {
	prefix := ""
	if e.Path != "" {
		prefix = e.Path + ": "
	}
	if e.Line == 0 {
		return prefix + e.Message
	}
	return fmt.Sprintf("%s%s at line %d column %d", prefix, e.Message, e.Line, e.Column)
}

type parser struct {
	b        []byte
	i, depth int
}

func (p *parser) space() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case ' ', '\t', '\r', '\n':
			p.i++
		default:
			return
		}
	}
}
func (p *parser) peek() byte {
	p.space()
	if p.i == len(p.b) {
		return 0
	}
	return p.b[p.i]
}
func (p *parser) err(status int, path, message string, pos int) *Error {
	if pos > len(p.b) {
		pos = len(p.b)
	}
	line, col := 1, 0
	for _, b := range p.b[:pos] {
		if b == '\n' {
			line++
			col = 0
		} else {
			col++
		}
	}
	category := Syntax
	if status == 422 {
		category = Data
	}
	return &Error{Category: category, Message: message, Path: path, Line: line, Column: col}
}
func (p *parser) eof(path, what string) *Error {
	return p.err(400, path, "EOF while parsing "+what, len(p.b))
}
func (p *parser) literal(path, text string) *Error {
	for j := 0; j < len(text); j++ {
		if p.i == len(p.b) {
			return p.eof(path, "a value")
		}
		if p.b[p.i] != text[j] {
			return p.err(400, path, "expected ident", p.i+1)
		}
		p.i++
	}
	return nil
}
func hex(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'a' && b <= 'f':
		return int(b-'a') + 10
	case b >= 'A' && b <= 'F':
		return int(b-'A') + 10
	}
	return -1
}
func (p *parser) hex4(path string) (int, *Error) {
	v := 0
	for j := 0; j < 4; j++ {
		if p.i == len(p.b) {
			return 0, p.eof(path, "a string")
		}
		n := hex(p.b[p.i])
		p.i++
		if n < 0 {
			return 0, p.err(400, path, "invalid escape", p.i)
		}
		v = v*16 + n
	}
	return v, nil
}
func (p *parser) str(path string) (string, *Error) {
	start := p.i
	p.i++
	segment := p.i
	invalidUTF8 := false
	// Source large body work runs off the async runtime. Go scans cooperate
	// at bounded byte intervals so a long string cannot monopolize one P.
	// This does not alter cursor/escape/UTF-8 validation or error precedence.
	yieldAt := p.i + 64*1024
	for p.i < len(p.b) {
		if p.i >= yieldAt {
			runtime.Gosched()
			yieldAt = p.i + 64*1024
		}
		c := p.b[p.i]
		p.i++
		if c == '"' {
			if invalidUTF8 || !utf8.Valid(p.b[segment:p.i-1]) {
				return "", p.err(400, path, "invalid unicode code point", p.i)
			}
			var out string
			_ = json.Unmarshal(p.b[start:p.i], &out)
			return out, nil
		}
		if c < 32 {
			return "", p.err(400, path, "control character (\\u0000-\\u001F) found while parsing a string", p.i)
		}
		if c != '\\' {
			continue
		}
		// SliceRead accumulates bytes across escapes and validates UTF8 only
		// when the closing quote is reached. An invalid escape encountered first
		// wins over invalid UTF8 already copied into its scratch buffer.
		if !utf8.Valid(p.b[segment : p.i-1]) {
			invalidUTF8 = true
		}
		if p.i == len(p.b) {
			return "", p.eof(path, "a string")
		}
		escape := p.b[p.i]
		p.i++
		switch escape {
		case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		case 'u':
			code, e := p.hex4(path)
			if e != nil {
				return "", e
			}
			if code >= 0xdc00 && code <= 0xdfff {
				return "", p.err(400, path, "lone leading surrogate in hex escape", p.i)
			}
			if code >= 0xd800 && code <= 0xdbff {
				for _, want := range []byte{'\\', 'u'} {
					if p.i == len(p.b) {
						return "", p.eof(path, "a string")
					}
					got := p.b[p.i]
					p.i++
					if got != want {
						return "", p.err(400, path, "unexpected end of hex escape", p.i)
					}
				}
				low, e := p.hex4(path)
				if e != nil {
					return "", e
				}
				if low < 0xdc00 || low > 0xdfff {
					return "", p.err(400, path, "lone leading surrogate in hex escape", p.i)
				}
			}
		default:
			return "", p.err(400, path, "invalid escape", p.i)
		}
		segment = p.i
	}
	return "", p.eof(path, "a string")
}
func (p *parser) number(path string) *Error {
	start := p.i
	if p.b[p.i] == '-' {
		p.i++
		if p.i == len(p.b) {
			return p.eof(path, "a value")
		}
	}
	if p.b[p.i] == '0' {
		p.i++
		if p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			return p.err(400, path, "invalid number", p.i+1)
		}
	} else {
		if p.b[p.i] < '1' || p.b[p.i] > '9' {
			return p.err(400, path, "invalid number", p.i+1)
		}
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
		}
	}
	if p.i < len(p.b) && p.b[p.i] == '.' {
		p.i++
		before := p.i
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
		}
		if before == p.i {
			if p.i == len(p.b) {
				return p.eof(path, "a value")
			}
			return p.err(400, path, "invalid number", p.i+1)
		}
	}
	if p.i < len(p.b) && (p.b[p.i] == 'e' || p.b[p.i] == 'E') {
		p.i++
		if p.i < len(p.b) && (p.b[p.i] == '+' || p.b[p.i] == '-') {
			p.i++
		}
		before := p.i
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
		}
		if before == p.i {
			if p.i == len(p.b) {
				return p.eof(path, "a value")
			}
			return p.err(400, path, "invalid number", p.i+1)
		}
	}
	if _, e := parseNumber(string(p.b[start:p.i])); e != nil {
		return p.err(400, path, "number out of range", p.i)
	}
	return nil
}
func child(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
func (p *parser) any(path string) *Error {
	c := p.peek()
	if c == 0 {
		return p.eof(path, "a value")
	}
	switch c {
	case '"':
		_, e := p.str(path)
		return e
	case 't':
		return p.literal(path, "true")
	case 'f':
		return p.literal(path, "false")
	case 'n':
		return p.literal(path, "null")
	case '{', '[':
		p.depth++
		defer func() { p.depth-- }()
		if p.depth >= 128 {
			return p.err(400, path, "recursion limit exceeded", p.i+1)
		}
		object := c == '{'
		close := byte(']')
		if object {
			close = '}'
		}
		p.i++
		if p.peek() == close {
			p.i++
			return nil
		}
		index := 0
		for {
			nextPath := fmt.Sprintf("%s[%d]", path, index)
			if object {
				if p.peek() != '"' {
					if p.peek() == 0 {
						return p.eof(path, "an object")
					}
					return p.err(400, path, "key must be a string", p.i+1)
				}
				k, e := p.str(path)
				if e != nil {
					return e
				}
				nextPath = child(path, k)
				if p.peek() != ':' {
					if p.peek() == 0 {
						return p.eof(path, "an object")
					}
					return p.err(400, path, "expected `:`", p.i+1)
				}
				p.i++
			}
			if e := p.any(nextPath); e != nil {
				return e
			}
			c = p.peek()
			if c == close {
				p.i++
				return nil
			}
			if c == 0 {
				if object {
					return p.eof(path, "an object")
				}
				return p.eof(path, "a list")
			}
			if c != ',' {
				message := "expected `,` or `]`"
				if object {
					message = "expected `,` or `}`"
				}
				return p.err(400, path, message, p.i+1)
			}
			p.i++
			if p.peek() == close {
				return p.err(400, path, "trailing comma", p.i+1)
			}
			index++
		}
	default:
		if c == '-' || c >= '0' && c <= '9' {
			return p.number(path)
		}
		return p.err(400, path, "expected value", p.i+1)
	}
}

// ParseValue enforces serde_json::Value string/numeric/recursion rules; this is
// distinct from unknown struct fields, which intentionally use IgnoredAny.
func ParseValue(raw []byte) (json.RawMessage, error) {
	p := &parser{b: raw}
	if e := p.any(""); e != nil {
		return nil, e
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return nil, p.err(400, "", "trailing characters", p.i+1)
	}
	return append(json.RawMessage(nil), raw...), nil
}
