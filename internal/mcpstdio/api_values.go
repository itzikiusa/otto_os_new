package mcpstdio

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"strings"
)

// Source eq_ignore_ascii_case is narrower than Unicode case folding.
func toolsASCIIEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}
func toolsPickByName(items []any, name, what string) (any, error) {
	matches := []any{}
	for _, item := range items {
		if candidate, ok := serverValue(item, "name").(string); ok && toolsASCIIEqual(candidate, name) {
			matches = append(matches, item)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("no %s named '%s'", what, name)
	case 1:
		return matches[0], nil
	default:
		ids := make([]string, 0, len(matches))
		for _, item := range matches {
			id, ok := serverValue(item, "id").(string)
			if !ok {
				id = "<missing id>"
			}
			ids = append(ids, id)
		}
		return nil, fmt.Errorf("ambiguous %s '%s': %s", what, name, strings.Join(ids, ", "))
	}
}
func toolsCheckOverrideVars(value any) error {
	object, ok := value.(*orderedjson.Object)
	if !ok {
		return fmt.Errorf("argument `vars` must be an object")
	}
	var err error
	object.Range(func(key string, value any) bool {
		if text, ok := value.(string); ok && strings.Contains(text, "{{") {
			err = fmt.Errorf("vars override '%s' must not contain '{{'", key)
			return false
		}
		return true
	})
	return err
}
func toolsMergeUpsert(args, parsed, stored any) *orderedjson.Object {
	merged := orderedjson.New()
	for _, key := range []string{"name", "method", "url", "headers", "query", "body_mode", "body", "collection_id", "ssh_connection_id"} {
		if value, ok := serverField(stored, key); ok && value != nil {
			merged.Set(key, orderedjson.Clone(value))
		}
	}
	for _, key := range []string{"method", "url", "headers", "query", "body_mode", "body", "auth"} {
		if value, ok := serverField(parsed, key); ok {
			merged.Set(key, orderedjson.Clone(value))
		}
	}
	for _, key := range []string{"name", "method", "url", "headers", "query", "body_mode", "body", "auth", "collection_id"} {
		if value, ok := serverField(args, key); ok {
			merged.Set(key, orderedjson.Clone(value))
		}
	}
	if _, ok := merged.Get("method"); !ok {
		merged.Set("method", "GET")
	}
	if _, ok := merged.Get("body_mode"); !ok {
		merged.Set("body_mode", "none")
	}
	extras, passed := serverValue(args, "extras").(*orderedjson.Object)
	if passed {
		merged.Set("extras", orderedjson.Clone(extras))
	}
	if docs, ok := serverField(args, "docs_md"); ok {
		if !passed {
			extras, _ = serverValue(stored, "extras").(*orderedjson.Object)
		}
		next := orderedjson.New()
		if extras != nil {
			next = orderedjson.Clone(extras).(*orderedjson.Object)
		}
		if _, ok := next.Get("v"); !ok {
			next.Set("v", json.Number("1"))
		}
		next.Set("docs_md", orderedjson.Clone(docs))
		merged.Set("extras", next)
	}
	return merged
}
