package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"otto/internal/mcp/valuejson"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"sort"
	"strings"
)

func rustDebugString(text string) string { return rustdebug.Quote(text) }
func canonicalString(value any) (string, error) {
	switch v := value.(type) {
	case *orderedjson.Object:
		object := make(map[string]any, v.Len())
		v.Range(func(key string, item any) bool { object[key] = item; return true })
		return canonicalString(object)
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			text, err := canonicalString(v[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, rustDebugString(key)+":"+text)
		}
		return "{" + strings.Join(parts, ",") + "}", nil
	case map[string]string:
		object := make(map[string]any, len(v))
		for key, item := range v {
			object[key] = item
		}
		return canonicalString(object)
	case []string:
		array := make([]any, len(v))
		for i, item := range v {
			array[i] = item
		}
		return canonicalString(array)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			text, err := canonicalString(item)
			if err != nil {
				return "", err
			}
			parts = append(parts, text)
		}
		return "[" + strings.Join(parts, ",") + "]", nil
	default:
		raw, err := valuejson.Marshal(value)
		return string(raw), err
	}
}

// CanonicalHash binds approvals to source-exact arguments. Source object keys
// use Rust Debug string escapes, while scalar strings use serde JSON escapes;
// this canonical text is a hash artifact and need not itself be valid JSON.
func CanonicalHash(value any) (string, error) {
	// Source hashes an already typed Value, without a deserialization step or
	// that step's128-level input limit. Recursive map/array traversal retains it.
	canonical, err := canonicalString(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:]), nil
}
