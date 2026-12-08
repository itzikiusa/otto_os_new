package serdejson

import "encoding/json"

// MapAccess key visitation has an unknown-key path before a key is decoded.
// At the root the path is observable as "?" but serde_path_to_error omits it
// from the rendered diagnostic; a literal decoded "?" key is different.
func unknownKeyError(e *Error, path string) *Error {
	e.Path = child(path, "?")
	e.suppressPath = path == ""
	return e
}

// typedMap preserves source map visitation: keys are strict UTF-8 strings and
// each value is validated before replacement of a previous duplicate key.
// Nested structs retain their own unknown-field IgnoredAny behavior.
func (p *parser) typedMap(element Field, path string) (map[string]json.RawMessage, *Error) {
	out := map[string]json.RawMessage{}
	e := p.visitMap(path, func(string) (Field, *Error) { return element, nil }, func(key string, raw json.RawMessage) { out[key] = append(json.RawMessage(nil), raw...) })
	if e != nil {
		return nil, e
	}
	return out, nil
}

// visitMap is the shared syntax/key/value visitor for typed maps and custom
// descriptor decoders. Every key is delivered before its colon/value is parsed.
func (p *parser) visitMap(path string, onKey func(string) (Field, *Error), onValue func(string, json.RawMessage)) *Error {
	if p.peek() != '{' {
		actual, e := p.unexpected(path)
		if e != nil {
			return e
		}
		return p.err(422, path, "invalid type: "+actual+", expected a map", p.i)
	}
	p.depth++
	defer func() { p.depth-- }()
	if p.depth >= 128 {
		return p.err(400, path, "recursion limit exceeded", p.i+1)
	}
	p.i++
	if p.peek() == '}' {
		p.i++
		return nil
	}
	if p.peek() == 0 {
		return unknownKeyError(p.eof(path, "an object"), path)
	}
	for {
		if p.peek() != '"' {
			if p.peek() == 0 {
				return unknownKeyError(p.eof(path, "a value"), path)
			}
			return unknownKeyError(p.err(400, path, "key must be a string", p.i+1), path)
		}
		key, e := p.str(child(path, "?"), true)
		if e != nil {
			if path == "" {
				e.suppressPath = true
			}
			return e
		}
		element, callbackError := onKey(key)
		if callbackError != nil {
			copy := *callbackError
			if copy.Line == 0 {
				located := p.err(400, "", copy.Message, p.i)
				copy.Line, copy.Column = located.Line, located.Column
			}
			return &copy
		}
		if p.peek() != ':' {
			if p.peek() == 0 {
				return p.eof(path, "an object")
			}
			return p.err(400, path, "expected `:`", p.i+1)
		}
		p.i++
		p.space()
		start := p.i
		if e = p.typed(element, child(path, key)); e != nil {
			if path == "" && key == "" {
				if e.Path != "" {
					e.Path = "." + e.Path
				}
				e.pathPresent = true
			}
			return e
		}
		if onValue != nil {
			onValue(key, p.b[start:p.i])
		}
		switch p.peek() {
		case '}':
			p.i++
			return nil
		case 0:
			return p.eof(path, "an object")
		case ',':
			p.i++
			if p.peek() == '}' {
				return unknownKeyError(p.err(400, path, "trailing comma", p.i+1), path)
			}
		default:
			return unknownKeyError(p.err(400, path, "expected `,` or `}`", p.i+1), path)
		}
	}
}

// ParseMap decodes a root string-keyed typed map with source Serde rules. The
// returned raw values retain the last occurrence after validating every value.
func ParseMap(raw []byte, element Field) (map[string]json.RawMessage, *Error) {
	p := parser{b: raw}
	out, e := p.typedMap(element, "")
	if e != nil {
		return nil, e
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return nil, p.err(400, "", "trailing characters", p.i+1)
	}
	return out, nil
}

// VisitMapPrefix visits one complete JSON object and returns its consumed byte
// count without requiring end-of-input. The trusted callback selects the typed
// value visitor at each key, including duplicate occurrences. Callback errors
// without coordinates are located at the decoded key's end, before colon/value.
func VisitMapPrefix(raw []byte, onKey func(string) (Field, *Error)) (int, *Error) {
	return VisitMapPrefixAtDepth(raw, onKey, 0)
}

// VisitMapPrefixAtDepth retains the parent container budget across custom
// descriptor visitors. depth counts containers entered before this object.
func VisitMapPrefixAtDepth(raw []byte, onKey func(string) (Field, *Error), depth int) (int, *Error) {
	p := parser{b: raw, depth: depth}
	if depth < 0 || depth >= 128 {
		return 0, p.err(422, "", "invalid inherited JSON depth", 0)
	}
	if onKey == nil {
		return 0, p.err(422, "", "map key visitor is not configured", 0)
	}
	e := p.visitMap("", onKey, nil)
	return p.i, e
}
