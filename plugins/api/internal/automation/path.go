package automation

import (
	"strconv"
	"strings"
)

func jsonPath(root any, path string) (any, bool) {
	path = strings.TrimPrefix(path, "$")
	current := root
	lookupKey := func(key string) bool {
		value, found := fields(current)[key]
		current = value
		return found
	}
	for len(path) > 0 {
		switch path[0] {
		case '.':
			path = path[1:]
		case '[':
			inner, tail, _ := strings.Cut(path[1:], "]")
			path = tail
			key := strings.TrimSpace(inner)
			quoted := len(key) >= 2 && (key[0] == '\'' || key[0] == '"') && key[0] == key[len(key)-1]
			if quoted {
				if !lookupKey(key[1 : len(key)-1]) {
					return nil, false
				}
			} else if index, err := strconv.ParseUint(strings.TrimPrefix(key, "+"), 10, 64); err == nil {
				items, _ := current.([]any)
				if index >= uint64(len(items)) {
					return nil, false
				}
				current = items[index]
			} else if !lookupKey(key) {
				return nil, false
			}
		default:
			end := strings.IndexAny(path, ".[")
			if end < 0 {
				end = len(path)
			}
			if !lookupKey(path[:end]) {
				return nil, false
			}
			path = path[end:]
		}
	}
	return current, true
}
