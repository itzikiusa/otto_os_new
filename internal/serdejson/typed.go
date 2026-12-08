package serdejson

import "fmt"

func indexPath(path string, index int) string { return fmt.Sprintf("%s[%d]", path, index) }

func (p *parser) array(f Field, path string) *Error {
	if f.FixedLength != nil {
		return p.fixedArray(f, path)
	}
	if p.peek() != '[' {
		actual, e := p.unexpected(path)
		if e != nil {
			return e
		}
		return p.err(422, path, "invalid type: "+actual+", expected a sequence", p.i)
	}
	if f.Element == nil {
		return p.err(422, path, "array element schema is not configured", p.i)
	}
	p.depth++
	defer func() { p.depth-- }()
	if p.depth >= 128 {
		return p.err(400, path, "recursion limit exceeded", p.i+1)
	}
	p.i++
	if p.peek() == ']' {
		p.i++
		return nil
	}
	for index := 0; ; index++ {
		if e := p.typed(*f.Element, indexPath(path, index)); e != nil {
			return e
		}
		c := p.peek()
		if c == ']' {
			p.i++
			return nil
		}
		if c == 0 {
			return p.eof(path, "a list")
		}
		if c != ',' {
			return p.err(400, path, "expected `,` or `]`", p.i+1)
		}
		p.i++
		if p.peek() == ']' {
			return p.err(400, path, "trailing comma", p.i+1)
		}
	}
}
func (p *parser) variant(name string, variants []string, path string) *Error {
	for _, v := range variants {
		if v == name {
			return nil
		}
	}
	names := ""
	for i, v := range variants {
		if i > 0 {
			names += ", "
		}
		names += "`" + v + "`"
	}
	expected := "one of " + names
	if len(variants) == 1 {
		expected = names
	}
	if len(variants) == 0 {
		expected = "no variants"
	}
	return p.err(422, path, "unknown variant `"+name+"`, expected "+expected, p.i)
}
func (p *parser) enum(variants []string, path string) (string, *Error) {
	c := p.peek()
	if c == '"' {
		value, e := p.str(path, true)
		if e != nil {
			return "", e
		}
		return value, p.variant(value, variants, path)
	}
	if c != '{' {
		if p.content {
			actual, e := p.unexpected(path)
			if e != nil {
				return "", e
			}
			return "", p.err(422, path, "invalid type: "+actual+", expected string or map", p.i)
		}
		if c == 0 {
			return "", p.eof(path, "a value")
		}
		return "", p.err(400, path, "expected value", p.i+1)
	}
	p.depth++
	defer func() { p.depth-- }()
	if p.depth >= 128 {
		return "", p.err(400, path, "recursion limit exceeded", p.i+1)
	}
	p.i++
	c = p.peek()
	if c == 0 {
		return "", p.eof(path, "an object")
	}
	if c == '}' {
		return "", p.err(400, path, "expected value", p.i+1)
	}
	if c != '"' {
		return "", p.err(400, path, "key must be a string", p.i+1)
	}
	name, e := p.str(path, true)
	if e != nil {
		return "", e
	}
	if e = p.variant(name, variants, path); e != nil {
		return "", e
	}
	if p.peek() != ':' {
		if p.peek() == 0 {
			return "", p.eof(path, "an object")
		}
		return "", p.err(400, path, "expected `:`", p.i+1)
	}
	p.i++
	if p.peek() != 'n' {
		unitPath := child(path, name)
		actual, e := p.unexpected(unitPath)
		if e != nil {
			return "", e
		}
		return "", p.err(422, unitPath, "invalid type: "+actual+", expected unit", p.i)
	}
	if e = p.literal(path, "null"); e != nil {
		return "", e
	}
	c = p.peek()
	if c == 0 {
		return "", p.eof(path, "an object")
	}
	if c != '}' {
		return "", p.err(400, path, "expected value", p.i)
	}
	p.i++
	return name, nil
}
func ParseEnum(raw []byte, variants []string) (string, error) {
	p := &parser{b: raw}
	name, e := p.enum(variants, "")
	if e != nil {
		return "", e
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return "", p.err(400, "", "trailing characters", p.i+1)
	}
	return name, nil
}

// fixedArray follows serde_core ArrayVisitor and the source deserializer's
// end_seq: extra elements are never deserialized as T. Buffered Value reports
// its complete length; raw JSON reports trailing characters at the next token.
func (p *parser) fixedArray(f Field, path string) *Error {
	n := *f.FixedLength
	if n < 0 {
		return p.err(422, path, "fixed array length is negative", p.i)
	}
	expected := fmt.Sprintf("an array of length %d", n)
	if n == 0 {
		expected = "an empty array"
	}
	if p.peek() != '[' {
		actual, e := p.unexpected(path)
		if e != nil {
			return e
		}
		return p.err(422, path, "invalid type: "+actual+", expected "+expected, p.i)
	}
	if n > 0 && f.Element == nil {
		return p.err(422, path, "array element schema is not configured", p.i)
	}
	p.depth++
	defer func() { p.depth-- }()
	if p.depth >= 128 && !p.content {
		return p.err(400, path, "recursion limit exceeded", p.i+1)
	}
	p.i++
	for index := 0; index < n; index++ {
		c := p.peek()
		if c == ']' {
			p.i++
			return p.err(422, path, fmt.Sprintf("invalid length %d, expected %s", index, expected), p.i)
		}
		if c == 0 {
			return p.eof(path, "a list")
		}
		if index > 0 {
			if c != ',' {
				return p.err(400, path, "expected `,` or `]`", p.i+1)
			}
			p.i++
			c = p.peek()
			if c == ']' {
				return p.err(400, path, "trailing comma", p.i+1)
			}
			if c == 0 {
				return p.eof(path, "a value")
			}
		}
		if e := p.typed(*f.Element, indexPath(path, index)); e != nil {
			return e
		}
	}
	c := p.peek()
	if c == ']' {
		p.i++
		return nil
	}
	if !p.content {
		if c == 0 {
			return p.eof(path, "a list")
		}
		if c == ',' {
			p.i++
			if p.peek() == ']' {
				return p.err(400, path, "trailing comma", p.i+1)
			}
		}
		return p.err(400, path, "trailing characters", p.i+1)
	}
	total := n
	for c != ']' {
		if total > 0 {
			if c != ',' {
				if c == 0 {
					return p.eof(path, "a list")
				}
				return p.err(400, path, "expected `,` or `]`", p.i+1)
			}
			p.i++
		}
		if e := p.any(path, false); e != nil {
			return e
		}
		total++
		c = p.peek()
	}
	p.i++
	return p.err(422, path, fmt.Sprintf("invalid length %d, expected fewer elements in array", total), p.i)
}
