package k8s

import (
	"strings"
	"unicode/utf8"
)

func lossyUTF8(b []byte) string {
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			expected := 0
			switch {
			case b[0] >= 0xc2 && b[0] <= 0xdf:
				expected = 2
			case b[0] >= 0xe0 && b[0] <= 0xef:
				expected = 3
			case b[0] >= 0xf0 && b[0] <= 0xf4:
				expected = 4
			}
			for n < expected && n < len(b) {
				v := b[n]
				if v < 0x80 || v > 0xbf {
					break
				}
				if n == 1 && ((b[0] == 0xe0 && v < 0xa0) || (b[0] == 0xed && v > 0x9f) || (b[0] == 0xf0 && v < 0x90) || (b[0] == 0xf4 && v > 0x8f)) {
					break
				}
				n++
			}
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}

// LossyUTF8 exposes the same Rust String::from_utf8_lossy primitive to the
// monitoring leaf; partial multibyte sequences produce one replacement rune.
func LossyUTF8(b []byte) string { return lossyUTF8(b) }
