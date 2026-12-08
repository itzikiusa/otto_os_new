// Source form-urlencoding behavior shared with the existing AWS HTTP adapter.
package accesshttp

import (
	"strings"
	"unicode/utf8"
)

func formDecode(s string) string {
	raw := []byte(strings.ReplaceAll(s, "+", " "))
	out := make([]byte, 0, len(raw))
	hex := func(b byte) (byte, bool) {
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
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			hi, a := hex(raw[i+1])
			lo, b := hex(raw[i+2])
			if a && b {
				out = append(out, hi*16+lo)
				i += 2
				continue
			}
		}
		out = append(out, raw[i])
	}
	return lossy(out)
}
func lossy(raw []byte) string {
	var out strings.Builder
	for len(raw) > 0 {
		r, n := utf8.DecodeRune(raw)
		if r == utf8.RuneError && n == 1 {
			lead := raw[0]
			width := 1
			switch {
			case lead >= 0xc2 && lead <= 0xdf:
				width = 2
			case lead >= 0xe0 && lead <= 0xef:
				width = 3
			case lead >= 0xf0 && lead <= 0xf4:
				width = 4
			}
			take := 1
			for take < width && take < len(raw) {
				b := raw[take]
				valid := b >= 0x80 && b <= 0xbf
				if take == 1 {
					switch lead {
					case 0xe0:
						valid = b >= 0xa0 && b <= 0xbf
					case 0xed:
						valid = b >= 0x80 && b <= 0x9f
					case 0xf0:
						valid = b >= 0x90 && b <= 0xbf
					case 0xf4:
						valid = b >= 0x80 && b <= 0x8f
					}
				}
				if !valid {
					break
				}
				take++
			}
			out.WriteRune(utf8.RuneError)
			raw = raw[take:]
		} else {
			out.WriteRune(r)
			raw = raw[n:]
		}
	}
	return out.String()
}
