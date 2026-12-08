package sqlast

import (
	"encoding/json"
	"unicode/utf8"
)

// validWireJSON preserves arbitrary upstream AST depth. serde_json::Value's
// default 128-level deserializer limit is not a source AST serialization limit.
// encoding/json checks syntax, while these checks reject its Unicode replacement
// behavior for invalid UTF-8 and unpaired escaped UTF-16 surrogates.
func validWireJSON(raw []byte) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	inString := false
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			inString = !inString
		case '\\':
			if !inString {
				continue
			}
			i++
			if raw[i] != 'u' {
				continue
			}
			value := hexFour(raw[i+1 : i+5])
			i += 4
			if value >= 0xdc00 && value <= 0xdfff {
				return false
			}
			if value >= 0xd800 && value <= 0xdbff {
				if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
					return false
				}
				low := hexFour(raw[i+3 : i+7])
				if low < 0xdc00 || low > 0xdfff {
					return false
				}
				i += 6
			}
		}
	}
	return true
}
func hexFour(raw []byte) uint16 {
	var value uint16
	for _, b := range raw {
		value *= 16
		switch {
		case b >= '0' && b <= '9':
			value += uint16(b - '0')
		case b >= 'a' && b <= 'f':
			value += uint16(b - 'a' + 10)
		case b >= 'A' && b <= 'F':
			value += uint16(b - 'A' + 10)
		}
	}
	return value
}
