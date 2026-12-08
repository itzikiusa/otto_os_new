package agentrun

import (
	"otto/internal/textutil"
	"strings"
	"unicode"
)

func StripANSI(raw []byte) string {
	var text strings.Builder
	for _, r := range textutil.StripANSIBytes(raw) {
		switch r {
		case '\n', '\r', '\t':
			text.WriteByte(' ')
		default:
			if !unicode.IsControl(r) {
				text.WriteRune(r)
			}
		}
	}
	return text.String()
}
