package k8shttp

import "otto/internal/k8s"

// Source serde_urlencoded accepts malformed percent escapes literally, replaces
// each invalid UTF-8 subsequence, and only decodes '+' before percent escapes.
func formComponent(s string) string {
	hex := func(b byte) int {
		if b >= '0' && b <= '9' {
			return int(b - '0')
		}
		if b >= 'A' && b <= 'F' {
			return int(b - 'A' + 10)
		}
		if b >= 'a' && b <= 'f' {
			return int(b - 'a' + 10)
		}
		return -1
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, ' ')
		} else if s[i] == '%' && i+2 < len(s) && hex(s[i+1]) >= 0 && hex(s[i+2]) >= 0 {
			out = append(out, byte(hex(s[i+1])*16+hex(s[i+2])))
			i += 2
		} else {
			out = append(out, s[i])
		}
	}
	return k8s.LossyUTF8(out)
}
