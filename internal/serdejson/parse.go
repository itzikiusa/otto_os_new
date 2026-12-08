// Package serdejson preserves source Serde schema, Unicode and JSON value
// rules without depending on HTTP, profile state, secrets or daemon packages.
package serdejson

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Kind uint8

const (
	String Kind = iota
	Bool
	Value
	Enum
	Struct
	Array
	Int64
	Uint8
	Uint32
	Uint64
	Usize
	Map
	Float64
	VariantIdentifier
	IgnoredAny // Source serde::de::IgnoredAny: existing ignore_value semantics; typed enclosing map keys stay strict.
	Int32
	Uint16
)

type Field struct {
	Name     string
	Aliases  []string // Exact additional map keys; positional fields remain unchanged.
	Kind     Kind
	Required bool
	Default  bool // serde(default): allows a missing positional slot as well as map omission.
	Nullable bool
	Variants []string
	Schema   *Schema
	Element  *Field
	// FixedLength opts Array into Serde tuple/array visitor semantics; nil keeps Vec. Zero is a valid empty array.
	FixedLength *int
	Validate    func(json.RawMessage) error
	// Decode is a trusted internal typed visitor over the remaining input. It
	// returns consumed bytes even on error, allowing buffered child data errors
	// to be anchored by a containing deserializer without parsing twice.
	Decode func([]byte) (int, *Error)
}
type Schema struct {
	Name   string
	Fields []Field
	// SequenceFields preserves positional layouts when a struct gains map fields.
	// Nil uses Fields for both layouts.
	SequenceFields []Field
	// DenyUnknown opts in to Serde deny_unknown_fields. Rejection occurs
	// at the field identifier, before its colon/value is consumed.
	DenyUnknown bool
	// StrictUnknown captures unknown members as strict Content in encounter order.
	// Ordinary structs keep Serde IgnoredAny semantics unless opted in.
	StrictUnknown bool
	// Flatten collects unrecognized members as strict Serde Content, then
	// deserializes this schema after the containing map is consumed.
	Flatten *Schema
}

type Category uint8

const (
	Syntax Category = iota
	Data
)

type Error struct {
	Category      Category
	Message, Path string
	Line, Column  int
	pathPresent   bool // a real empty map-key segment still renders a prefix
	suppressPath  bool // unknown root-key segment renders no prefix
}

func (e *Error) Error() string {
	prefix := ""
	if (e.Path != "" || e.pathPresent) && !e.suppressPath {
		prefix = e.Path + ": "
	}
	if e.Line == 0 {
		return prefix + e.Message
	}
	return fmt.Sprintf("%s%s at line %d column %d", prefix, e.Message, e.Line, e.Column)
}

// Plain renders the same source diagnostic without serde_path_to_error's path.
// The original remains immutable for callers sharing an error.
func (e *Error) Plain() string {
	copy := *e
	copy.Path = ""
	copy.pathPresent = false
	copy.suppressPath = false
	return copy.Error()
}

type parser struct {
	b        []byte
	i, depth int
	content  bool // validating already captured Serde Content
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
func (p *parser) str(path string, strict bool) (string, *Error) {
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
			if strict && (invalidUTF8 || !utf8.Valid(p.b[segment:p.i-1])) {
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
		if strict && !utf8.Valid(p.b[segment:p.i-1]) {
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
			if strict && code >= 0xdc00 && code <= 0xdfff {
				return "", p.err(400, path, "lone leading surrogate in hex escape", p.i)
			}
			if strict && code >= 0xd800 && code <= 0xdbff {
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
func (p *parser) number(path string, ignore bool) *Error {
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
	if !ignore {
		if _, e := parseNumber(string(p.b[start:p.i])); e != nil {
			return p.err(400, path, "number out of range", p.i)
		}
	}
	return nil
}
func child(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}
func (p *parser) any(path string, ignore bool) *Error {
	if ignore {
		return p.ignored(path)
	}
	c := p.peek()
	if c == 0 {
		return p.eof(path, "a value")
	}
	switch c {
	case '"':
		_, e := p.str(path, !ignore)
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
				k, e := p.str(path, !ignore)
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
			if e := p.any(nextPath, ignore); e != nil {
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
			return p.number(path, ignore)
		}
		return p.err(400, path, "expected value", p.i+1)
	}
}
func (p *parser) unexpected(path string) (string, *Error) {
	c := p.peek()
	start := p.i
	switch c {
	case 0:
		return "", p.eof(path, "a value")
	case '[':
		return "sequence", nil
	case '{':
		return "map", nil
	case 'n':
		if e := p.literal(path, "null"); e != nil {
			return "", e
		}
		return "null", nil
	case 't':
		if e := p.literal(path, "true"); e != nil {
			return "", e
		}
		return "boolean `true`", nil
	case 'f':
		if e := p.literal(path, "false"); e != nil {
			return "", e
		}
		return "boolean `false`", nil
	case '"':
		s, e := p.str(path, true)
		if e != nil {
			return "", e
		}
		return "string " + strconv.Quote(s), nil
	default:
		if e := p.any(path, false); e != nil {
			return "", e
		}
		number, _ := parseNumber(string(p.b[start:p.i]))
		return number.unexpected(), nil
	}
}
func (p *parser) typed(f Field, path string) (result *Error) {
	c := p.peek()
	start := p.i
	defer func() {
		if result == nil && f.Validate != nil {
			raw := json.RawMessage(p.b[start:p.i])
			if f.Nullable && string(raw) == "null" {
				return
			}
			if e := f.Validate(raw); e != nil {
				result = p.err(422, path, e.Error(), p.i)
			}
		}
	}()
	if c == 'n' && f.Nullable {
		return p.literal(path, "null")
	}
	if f.Decode != nil {
		return p.custom(f.Decode, path)
	}
	switch f.Kind {
	case IgnoredAny:
		return p.any(path, true)
	case Value:
		return p.any(path, false)
	case Struct:
		if f.Schema == nil {
			return p.err(422, path, "nested struct schema is not configured", p.i)
		}
		_, e := p.structure(*f.Schema, path)
		return e
	case Map:
		if f.Element == nil {
			return p.err(422, path, "map element schema is not configured", p.i)
		}
		_, e := p.typedMap(*f.Element, path)
		return e
	case Array:
		return p.array(f, path)
	case Enum:
		_, e := p.enum(f.Variants, path)
		return e
	case Uint8, Uint16, Uint32, Uint64, Usize:
		bits, name := unsignedKind(f.Kind)
		return p.unsigned(bits, name, path)
	case Float64:
		if c == '-' || c >= '0' && c <= '9' {
			return p.number(path, false)
		}
	case Int32:
		return p.signed(32, "i32", path)
	case Int64:
		if c == '-' || c >= '0' && c <= '9' {
			if e := p.number(path, false); e != nil {
				return e
			}
			number, _ := parseNumber(string(p.b[start:p.i]))
			if number.kind == signedNumber || number.kind == unsignedNumber && number.unsigned <= uint64(1<<63-1) {
				return nil
			}
			reason := "invalid type: "
			if number.kind == unsignedNumber {
				reason = "invalid value: "
			}
			return p.err(422, path, reason+number.unexpected()+", expected i64", p.i)
		}
	case String, VariantIdentifier:
		if c == '"' {
			name, e := p.str(path, true)
			if e == nil && f.Kind == VariantIdentifier && len(f.Variants) > 0 {
				return p.variant(name, f.Variants, path)
			}
			return e
		}
	case Bool:
		if c == 't' {
			return p.literal(path, "true")
		}
		if c == 'f' {
			return p.literal(path, "false")
		}
	}
	actual, e := p.unexpected(path)
	if e != nil {
		return e
	}
	expected := "a string"
	switch f.Kind {
	case Bool:
		expected = "a boolean"
	case Int64:
		expected = "i64"
	case Float64:
		expected = "f64"
	case VariantIdentifier:
		expected = "variant identifier"
	case Array:
		expected = "a sequence"
	}
	return p.err(422, path, "invalid type: "+actual+", expected "+expected, p.i)
}
func Parse(raw []byte, s Schema) (map[string]json.RawMessage, *Error) {
	p := &parser{b: raw}
	out, e := p.structure(s, "")
	if e != nil {
		return nil, e
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return nil, p.err(400, "", "trailing characters", p.i+1)
	}
	return out, nil
}
func (p *parser) structure(s Schema, basePath string) (map[string]json.RawMessage, *Error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth >= 128 {
		return nil, p.err(400, basePath, "recursion limit exceeded", p.i+1)
	}
	raw := p.b
	out := map[string]json.RawMessage{}
	fields := map[string]Field{}
	for _, f := range s.Fields {
		fields[f.Name] = f
		for _, alias := range f.Aliases {
			fields[alias] = f
		}
	}
	c := p.peek()
	if c != '{' && (c != '[' || s.Flatten != nil) {
		actual, e := p.unexpected(basePath)
		if e != nil {
			return nil, e
		}
		return nil, p.err(422, basePath, "invalid type: "+actual+", expected struct "+s.Name, p.i)
	}
	sequence := c == '['
	if sequence && s.SequenceFields != nil {
		s.Fields = s.SequenceFields
	}
	flattened := []byte{'{'}
	flatCount := 0
	p.i++
	index := 0
	for {
		c = p.peek()
		close := byte('}')
		if sequence {
			close = ']'
		}
		if c == close {
			p.i++
			break
		}
		if c == 0 {
			what := "an object"
			if sequence {
				what = "a list"
			}
			return nil, p.eof(basePath, what)
		}
		var f Field
		var known bool
		var key, path string
		if sequence {
			if index >= len(s.Fields) {
				if p.content {
					count := index
					for {
						if e := p.any(basePath, false); e != nil {
							return nil, e
						}
						count++
						if p.peek() != ',' {
							break
						}
						p.i++
					}
					unit := "elements"
					if len(s.Fields) == 1 {
						unit = "element"
					}
					return nil, p.err(422, basePath, fmt.Sprintf("invalid length %d, expected %d %s in sequence", count, len(s.Fields), unit), p.i)
				}
				return nil, p.err(400, basePath, "trailing characters", p.i+1)
			}
			f = s.Fields[index]
			known = true
			key = f.Name
			path = fmt.Sprintf("%s[%d]", basePath, index)
		} else {
			if c != '"' {
				return nil, p.err(400, basePath, "key must be a string", p.i+1)
			}
			var e *Error
			key, e = p.str(basePath, true)
			if e != nil {
				if s.DenyUnknown {
					return nil, unknownKeyError(e, basePath)
				}
				return nil, e
			}
			f, known = fields[key]
			if !known && s.DenyUnknown {
				names := make([]string, 0, len(s.Fields))
				for _, field := range s.Fields {
					names = append(names, "`"+field.Name+"`")
					for _, alias := range field.Aliases {
						names = append(names, "`"+alias+"`")
					}
				}
				expected := "there are no fields"
				if len(names) == 1 {
					expected = "expected " + names[0]
				} else if len(names) > 1 {
					expected = "expected one of " + strings.Join(names, ", ")
				}
				// Serde creates the identifier error before reading its value,
				// then deserialize_struct runs end_map before fix_position.
				// Only whitespace and an immediate closing brace can advance
				// that source error's initially unset position.
				p.space()
				if p.i < len(p.b) && p.b[p.i] == '}' {
					p.i++
				}
				e := p.err(422, child(basePath, key), "unknown field `"+key+"`, "+expected, p.i)
				if basePath == "" && key == "" {
					e.pathPresent = true
				}
				return nil, e
			}
			if known {
				if _, duplicate := out[f.Name]; duplicate {
					return nil, p.err(422, basePath, "duplicate field `"+f.Name+"`", p.i)
				}
			}
			if p.peek() != ':' {
				if p.peek() == 0 {
					return nil, p.eof(basePath, "an object")
				}
				return nil, p.err(400, basePath, "expected `:`", p.i+1)
			}
			p.i++
			path = child(basePath, key)
		}
		p.space()
		start := p.i
		var e *Error
		if known {
			e = p.typed(f, path)
		} else {
			e = p.any(child(basePath, key), s.Flatten == nil && !s.StrictUnknown)
		}
		if e != nil {
			return nil, e
		}
		if known {
			out[f.Name] = append(json.RawMessage(nil), raw[start:p.i]...)
		} else if s.Flatten != nil {
			if flatCount > 0 {
				flattened = append(flattened, ',')
			}
			flatCount++
			quoted, _ := json.Marshal(key)
			flattened = append(flattened, quoted...)
			flattened = append(flattened, ':')
			flattened = append(flattened, raw[start:p.i]...)
		}
		index++
		c = p.peek()
		if c == close {
			p.i++
			break
		}
		if c == 0 {
			what := "an object"
			if sequence {
				what = "a list"
			}
			return nil, p.eof(basePath, what)
		}
		if c != ',' {
			message := "expected `,` or `}`"
			if sequence {
				message = "expected `,` or `]`"
			}
			e := p.err(400, basePath, message, p.i+1)
			if !sequence {
				e = unknownKeyError(e, basePath)
			}
			return nil, e
		}
		p.i++
		if p.peek() == close {
			e := p.err(400, basePath, "trailing comma", p.i+1)
			if !sequence {
				e = unknownKeyError(e, basePath)
			}
			return nil, e
		}
	}
	if sequence {
		for i := index; i < len(s.Fields); i++ {
			if !s.Fields[i].Default {
				unit := "elements"
				if len(s.Fields) == 1 {
					unit = "element"
				}
				return nil, p.err(422, basePath, fmt.Sprintf("invalid length %d, expected struct %s with %d %s", i, s.Name, len(s.Fields), unit), p.i)
			}
		}
	}

	for _, f := range s.Fields {
		if f.Required {
			if _, ok := out[f.Name]; !ok {
				message := "missing field `" + f.Name + "`"
				if sequence {
					message = fmt.Sprintf("invalid length %d, expected struct %s with %d elements", index, s.Name, len(s.Fields))
				}
				return nil, p.err(422, basePath, message, p.i)
			}
		}
	}
	if s.Flatten != nil {
		flattened = append(flattened, '}')
		captured := parser{b: flattened, content: true}
		values, e := captured.structure(*s.Flatten, basePath)
		if e != nil {
			return nil, p.err(422, basePath, e.Message, p.i)
		}
		for key, value := range values {
			out[key] = value
		}
	}
	return out, nil
}
