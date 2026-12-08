// Package sourceform preserves source form_urlencoded component decoding.
package sourceform

import "otto/internal/rustutf8"

// DecodeComponent performs one decoding pass. Invalid percent sequences remain
// literal, plus becomes space, and ill-formed decoded UTF8 uses Rust grouping.
func DecodeComponent(input string) string {
	raw := make([]byte, 0, len(input))
	for i := 0; i < len(input); i++ {
		if input[i] == '+' {
			raw = append(raw, ' ')
			continue
		}
		if input[i] == '%' && i+2 < len(input) {
			hi, a := hex(input[i+1])
			lo, b := hex(input[i+2])
			if a && b {
				raw = append(raw, hi<<4|lo)
				i += 2
				continue
			}
		}
		raw = append(raw, input[i])
	}
	return rustutf8.Lossy(raw)
}
func hex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	}
	return 0, false
}
