package skillevalcore

import "strings"

func safeRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
}
func IsSafeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if !safeRune(r) {
			return false
		}
	}
	return true
}
func SanitizeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if safeRune(r) {
			return r
		}
		return '-'
	}, s)
	s = strings.Trim(s, "-")
	if s == "" {
		return "skill"
	}
	return s
}
func ShortID(id string) string {
	var b strings.Builder
	n := 0
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			if r >= 'A' && r <= 'Z' {
				r += 32
			}
			b.WriteRune(r)
			n++
			if n == 6 {
				break
			}
		}
	}
	return b.String()
}
func take(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
