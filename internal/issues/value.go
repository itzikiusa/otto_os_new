package issues

import (
	"otto/internal/orderedjson"
	"sort"
)

// Raw ingress uses ordered Objects. Legacy Go maps have already lost their
// insertion order and retain a deterministic key order for typed callers.
func issueObjectGet(value any, key string) (any, bool) {
	switch v := value.(type) {
	case *orderedjson.Object:
		return v.Get(key)
	case map[string]any:
		x, ok := v[key]
		return x, ok
	case ADFDocument:
		x, ok := v[key]
		return x, ok
	}
	return nil, false
}
func issueObjectKeys(value any) []string {
	keys := []string{}
	switch v := value.(type) {
	case *orderedjson.Object:
		v.Range(func(k string, _ any) bool { keys = append(keys, k); return true })
	case map[string]any:
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	case ADFDocument:
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}
	return keys
}

// Typed values use the shared source scalar/string encoder without reparsing.
func issueCompactValue(value any) string {
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		return "null"
	}
	return string(raw)
}
