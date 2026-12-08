package serdejson

// signed uses the existing source ParserNumber materialization and diagnostic
// formatter. Width checking must precede Go decoding and retain the cursor's
// original type/value rejection point (including containers' opening token).
func (p *parser) signed(bits int, typeName, path string) *Error {
	c := p.peek()
	start := p.i
	if c == '-' || c >= '0' && c <= '9' {
		if e := p.number(path, false); e != nil {
			return e
		}
		number, _ := parseNumber(string(p.b[start:p.i]))
		if number.kind == signedNumber && number.signed >= -(int64(1)<<uint(bits-1)) || number.kind == unsignedNumber && number.unsigned <= (uint64(1)<<uint(bits-1))-1 {
			return nil
		}
		reason := "invalid type: "
		if number.kind == signedNumber || number.kind == unsignedNumber {
			reason = "invalid value: "
		}
		return p.err(422, path, reason+number.unexpected()+", expected "+typeName, p.i)
	}
	actual, e := p.unexpected(path)
	if e != nil {
		return e
	}
	return p.err(422, path, "invalid type: "+actual+", expected "+typeName, p.i)
}
