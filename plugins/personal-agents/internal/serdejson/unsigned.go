package serdejson

import "errors"

func unsignedKind(kind Kind) (int, string) {
	switch kind {
	case Uint8:
		return 8, "u8"
	case Uint16:
		return 16, "u16"
	case Uint32:
		return 32, "u32"
	case Usize:
		return 64, "usize" // Source macOS daemon and rewrite are 64-bit.
	default:
		return 64, "u64"
	}
}

// unsigned rejects a container at its opening token, before traversing any
// payload. Both schema decoding and standalone validation use this same parser
// and the existing Serde number/unexpected formatter.
func (p *parser) unsigned(bits int, typeName, path string) *Error {
	c := p.peek()
	start := p.i
	if c == '-' || c >= '0' && c <= '9' {
		if e := p.number(path, false); e != nil {
			return e
		}
		number, _ := parseNumber(string(p.b[start:p.i]))
		if number.kind == unsignedNumber && (bits == 64 || number.unsigned <= (uint64(1)<<uint(bits))-1) {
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

// ValidateUnsigned validates a standalone source Serde unsigned integer. It
// returns only the diagnostic message. Typed schema fields should use Uint8,
// Uint32, Uint64 or Usize to preserve rejection coordinates as well.
func ValidateUnsigned(raw []byte, bits int, typeName string) error {
	if bits < 1 || bits > 64 {
		return errors.New("unsupported unsigned bit width")
	}
	p := parser{b: raw}
	if e := p.unsigned(bits, typeName, ""); e != nil {
		return errors.New(e.Message)
	}
	if p.peek() != 0 || p.i != len(p.b) {
		return errors.New("trailing characters")
	}
	return nil
}
