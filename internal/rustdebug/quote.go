// Package rustdebug formats a Go string using the verified source Rust Debug
// string escapes. It is a string quoting primitive, not a JSON encoder.
package rustdebug

import (
	"sort"
	"strconv"
	"strings"
)

// Quote returns the Rust Debug representation, including surrounding quotes.
func Quote(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		switch r {
		case 0:
			out.WriteString(`\0`)
		case '\t':
			out.WriteString(`\t`)
		case '\r':
			out.WriteString(`\r`)
		case '\n':
			out.WriteString(`\n`)
		case '\\':
			out.WriteString(`\\`)
		case '"':
			out.WriteString(`\"`)
		default:
			i := sort.Search(len(rustDebugRanges), func(i int) bool { return rustDebugRanges[i][1] >= r })
			if i < len(rustDebugRanges) && rustDebugRanges[i][0] <= r {
				out.WriteString(`\u{`)
				out.WriteString(strconv.FormatInt(int64(r), 16))
				out.WriteByte('}')
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
