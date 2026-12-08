package serdejson

// ignored follows serde_json::Deserializer::ignore_value's iterative frame
// stack. IgnoredAny deliberately does not impose typed Value's recursion bound
// or validate UTF8/surrogate codepoints, but still validates JSON grammar and
// four hex digits per unicode escape. Do not replace it with a strict Value
// parse: doing so changes the source's forward-compatible unknown fields.
func (p *parser) ignored(path string) *Error {
	var stack []byte
	var enclosing byte
	for {
		c := p.peek()
		if c == 0 {
			return p.eof(path, "a value")
		}
		var frame byte
		switch c {
		case 'n':
			if e := p.literal(path, "null"); e != nil {
				return e
			}
		case 't':
			if e := p.literal(path, "true"); e != nil {
				return e
			}
		case 'f':
			if e := p.literal(path, "false"); e != nil {
				return e
			}
		case '"':
			if _, e := p.str(path, false); e != nil {
				return e
			}
		case '[', '{':
			if enclosing != 0 {
				stack = append(stack, enclosing)
				enclosing = 0
			}
			p.i++
			frame = c
		default:
			if c == '-' || c >= '0' && c <= '9' {
				if e := p.number(path, true); e != nil {
					return e
				}
			} else {
				return p.err(400, path, "expected value", p.i+1)
			}
		}
		acceptComma := false
		if frame == 0 {
			acceptComma = true
			if enclosing != 0 {
				frame = enclosing
				enclosing = 0
			} else if len(stack) > 0 {
				frame = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
			} else {
				return nil
			}
		}
		for {
			c = p.peek()
			if c == ',' && acceptComma {
				p.i++
				break
			}
			if c == ']' && frame == '[' || c == '}' && frame == '{' {
				p.i++
				if len(stack) == 0 {
					return nil
				}
				frame = stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				acceptComma = true
				continue
			}
			if c == 0 {
				if frame == '[' {
					return p.eof(path, "a list")
				}
				return p.eof(path, "an object")
			}
			if acceptComma {
				message := "expected `,` or `}`"
				if frame == '[' {
					message = "expected `,` or `]`"
				}
				return p.err(400, path, message, p.i+1)
			}
			break
		}
		if frame == '{' {
			if p.peek() != '"' {
				if p.peek() == 0 {
					return p.eof(path, "an object")
				}
				return p.err(400, path, "key must be a string", p.i+1)
			}
			if _, e := p.str(path, false); e != nil {
				return e
			}
			if p.peek() != ':' {
				if p.peek() == 0 {
					return p.eof(path, "an object")
				}
				return p.err(400, path, "expected `:`", p.i+1)
			}
			p.i++
		}
		enclosing = frame
	}
}
