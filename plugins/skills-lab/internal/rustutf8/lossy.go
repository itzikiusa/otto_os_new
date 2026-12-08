// Package rustutf8 preserves Rust String::from_utf8_lossy decoding.
package rustutf8

import (
	"strings"
	"unicode/utf8"
)

// Lossy preserves source String::from_utf8_lossy grouping; unlike Go
// strings.ToValidUTF8, consecutive invalid leading bytes stay separate.
func Lossy(raw []byte) string {
	var decoded strings.Builder
	start := 0
	for i := 0; i < len(raw); {
		if raw[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, n := utf8.DecodeRune(raw[i:])
		if r != utf8.RuneError || n != 1 {
			i += n
			continue
		}
		if start == 0 {
			decoded.Grow(len(raw))
		}
		decoded.Write(raw[start:i])
		// Rust emits one replacement for a valid but incomplete encoding prefix,
		// and one per invalid leading byte. Go's decoder consumes one byte for both.
		width := 0
		b := raw[i]
		switch {
		case b >= 0xc2 && b <= 0xdf:
			width = 2
		case b >= 0xe0 && b <= 0xef:
			width = 3
		case b >= 0xf0 && b <= 0xf4:
			width = 4
		}
		consumed := 1
		for j := 1; j < width && i+j < len(raw); j++ {
			next := raw[i+j]
			if next < 0x80 || next > 0xbf {
				break
			}
			if j == 1 && ((b == 0xe0 && next < 0xa0) || (b == 0xed && next >= 0xa0) || (b == 0xf0 && next < 0x90) || (b == 0xf4 && next >= 0x90)) {
				break
			}
			consumed++
		}
		decoded.WriteRune(utf8.RuneError)
		i += consumed
		start = i
	}
	if start == 0 {
		return string(raw)
	}
	decoded.Write(raw[start:])
	return decoded.String()
}
