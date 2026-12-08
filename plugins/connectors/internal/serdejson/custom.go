package serdejson

import (
	"encoding/json"
	"strings"
)

// DecodeFieldPrefix visits one typed value without requiring end-of-input.
// The original owned bytes and count include leading whitespace.
func DecodeFieldPrefix(raw []byte, field Field) (json.RawMessage, int, *Error) {
	return DecodeFieldPrefixAtDepth(raw, field, 0)
}

// DecodeFieldPrefixAtDepth continues a trusted custom visitor with the number
// of JSON containers already entered by its parent, retaining the same limit.
func DecodeFieldPrefixAtDepth(raw []byte, field Field, depth int) (json.RawMessage, int, *Error) {
	p := parser{b: raw, depth: depth}
	if depth < 0 || depth >= 128 {
		return nil, 0, p.err(422, "", "invalid inherited JSON depth", 0)
	}
	e := p.typed(field, "")
	if e != nil {
		return nil, p.i, e
	}
	return append(json.RawMessage(nil), raw[:p.i]...), p.i, nil
}

// DecodePrefix visits one struct without requiring end-of-input. Its consumed
// count includes any leading whitespace. Callers can compose typed visitors
// inside arrays/maps without introducing a separate JSON token scanner.
func DecodePrefix(raw []byte, schema Schema) (map[string]json.RawMessage, int, *Error) {
	p := parser{b: raw}
	values, e := p.structure(schema, "")
	return values, p.i, e
}

// ParseField validates one complete typed value, including root arrays/maps or
// trusted custom visitors, and returns an owned copy of its original JSON.
func ParseField(raw []byte, field Field) (json.RawMessage, *Error) {
	p := parser{b: raw}
	if e := p.typed(field, ""); e != nil {
		return nil, e
	}
	end := p.i
	if p.peek() != 0 || p.i != len(raw) {
		return nil, p.err(400, "", "trailing characters", p.i+1)
	}
	return append(json.RawMessage(nil), raw[:end]...), nil
}

func (p *parser) custom(decode func([]byte) (int, *Error), path string) *Error {
	start := p.i
	n, e := decode(p.b[start:])
	if n < 0 || n > len(p.b)-start || e == nil && n == 0 {
		return p.err(422, path, "typed decoder consumed invalid byte count", start)
	}
	p.i = start + n
	if e == nil {
		return nil
	}
	out := *e
	if e.Line > 0 {
		// Errors use byte columns, matching the existing parser and source.
		line, position := 1, 0
		for position < len(p.b)-start && line < e.Line {
			if p.b[start+position] == '\n' {
				line++
			}
			position++
		}
		position += e.Column
		if position > len(p.b)-start {
			position = len(p.b) - start
		}
		located := p.err(400, "", e.Message, start+position)
		out.Line, out.Column = located.Line, located.Column
	} else if path != "" {
		// serde_json fixes a buffered visitor's location at the next byte
		// (usually the containing delimiter), not the consumed value's end.
		located := p.err(400, "", e.Message, p.i+1)
		out.Line, out.Column = located.Line, located.Column
	}
	if path != "" {
		if e.Path == "" {
			out.Path = path
		} else if strings.HasPrefix(e.Path, "[") {
			out.Path = path + e.Path
		} else {
			out.Path = path + "." + e.Path
		}
		out.suppressPath = false
	}
	return &out
}
