package sourceform

import "strings"

// Pair retains the encounter order of source form_urlencoded parsing. Unknown
// keys and duplicates belong to the caller's typed schema, not this decoder.
type Pair struct{ Key, Value string }

func Pairs(raw string) []Pair {
	out := []Pair{}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		key, value, _ := strings.Cut(part, "=")
		out = append(out, Pair{DecodeComponent(key), DecodeComponent(value)})
	}
	return out
}
