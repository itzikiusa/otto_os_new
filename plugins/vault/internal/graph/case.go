package graph

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// lower mirrors the Rust default Unicode lowercase used for Vault types and
// ghost keys. Go's simple mapping omits dotted I and context-sensitive sigma.
func lower(value string) string {
	if !strings.ContainsAny(value, "İΣ") {
		return strings.ToLower(value)
	}
	var out strings.Builder
	out.Grow(len(value))
	previousCased := false
	for index, r := range value {
		switch r {
		case 'İ':
			out.WriteString("i\u0307")
		case 'Σ':
			sigma := 'σ'
			if previousCased && !nextCased(value[index+utf8.RuneLen(r):]) {
				sigma = 'ς'
			}
			out.WriteRune(sigma)
		default:
			out.WriteRune(unicode.ToLower(r))
		}
		if !caseIgnorable(r) {
			previousCased = cased(r)
		}
	}
	return out.String()
}

func nextCased(value string) bool {
	for _, r := range value {
		if !caseIgnorable(r) {
			return cased(r)
		}
	}
	return false
}

func cased(r rune) bool {
	return unicode.In(r, unicode.Ll, unicode.Lu, unicode.Lt, unicode.Other_Lowercase, unicode.Other_Uppercase)
}

func caseIgnorable(r rune) bool {
	// Unicode's Case_Ignorable also includes Word_Break=MidLetter,
	// MidNumLet or Single_Quote characters outside these main categories.
	if strings.ContainsRune("'.:··՟״‘’․‧︓﹒﹕＇．：", r) {
		return true
	}
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk)
}
