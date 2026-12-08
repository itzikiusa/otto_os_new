package apiclient

import (
	"strconv"
	"strings"
)

// JSONPath implements the source's deliberately tolerant dot/bracket subset.
// The bool distinguishes a present JSON null from an absent field.
func JSONPath(root any, path string) (any, bool) {
	path = strings.TrimPrefix(path, "$")
	cur := root
	key := func(s string) bool {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur, ok = m[s]
		return ok
	}
	for len(path) > 0 {
		if path[0] == '.' {
			path = path[1:]
			continue
		}
		if path[0] == '[' {
			end := strings.IndexByte(path, ']')
			if end < 0 {
				end = len(path)
			}
			inner := strings.TrimSpace(path[1:end])
			if end < len(path) {
				path = path[end+1:]
			} else {
				path = ""
			}
			quoted := len(inner) >= 2 && ((inner[0] == '\'' && inner[len(inner)-1] == '\'') || (inner[0] == '"' && inner[len(inner)-1] == '"'))
			if quoted {
				if !key(inner[1 : len(inner)-1]) {
					return nil, false
				}
			} else if n, err := strconv.ParseUint(inner, 10, 64); err == nil {
				a, ok := cur.([]any)
				if !ok || n >= uint64(len(a)) {
					return nil, false
				}
				cur = a[n]
			} else if !key(inner) {
				return nil, false
			}
		} else {
			end := strings.IndexAny(path, ".[")
			if end < 0 {
				end = len(path)
			}
			if !key(path[:end]) {
				return nil, false
			}
			path = path[end:]
		}
	}
	return cur, true
}
