package product

import (
	"reflect"
	"strings"

	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/textutil"
)

// Values are parsed once from original bytes through shared source serde;
// comparison ignores object insertion order but retains number kinds/bits.
func discoveryComparable(value any) any {
	switch v := value.(type) {
	case *orderedjson.Object:
		m := make(map[string]any, v.Len())
		v.Range(func(k string, x any) bool { m[k] = discoveryComparable(x); return true })
		return m
	case []any:
		a := make([]any, len(v))
		for i, x := range v {
			a[i] = discoveryComparable(x)
		}
		return a
	default:
		return v
	}
}
func splitDiscoveryActions(raw string) (string, *string) {
	var found any
	_, ok := textutil.ExtractJSONRawWhere(raw, func(span string) bool {
		value, e := orderedjson.Decode([]byte(span))
		if e != nil {
			return false
		}
		actions, ok := discoveryValueGet(value, "actions").([]any)
		if !ok || len(actions) == 0 {
			return false
		}
		found = value
		return true
	})
	if !ok {
		return strings.TrimSpace(raw), nil
	}
	wire, e := orderedjson.Marshal(discoveryValueGet(found, "actions"))
	if e != nil {
		return strings.TrimSpace(raw), nil
	}
	actions := string(wire)
	markdown := strings.TrimSpace(raw)
	if start, end, ok := discoveryActionsSpan(raw, found); ok {
		before, after := strings.TrimRightFunc(raw[:start], discoveryWhitespace), strings.TrimLeftFunc(raw[end:], discoveryWhitespace)
		switch {
		case before != "" && after != "":
			markdown = before + "\n\n" + after
		case before != "":
			markdown = before
		default:
			markdown = after
		}
	}
	if markdown == "" {
		markdown = "Here are some suggestions."
	}
	return markdown, &actions
}
func discoveryWhitespace(r rune) bool { return strings.TrimSpace(string(r)) == "" }
func discoveryActionsSpan(raw string, found any) (int, int, bool) {
	equal := func(value any) bool { return reflect.DeepEqual(discoveryComparable(value), discoveryComparable(found)) }
	const fence = "```json"
	from := 0
	for {
		rel := strings.Index(raw[from:], fence)
		if rel < 0 {
			break
		}
		start := from + rel
		bodyStart := start + len(fence)
		endRel := strings.Index(raw[bodyStart:], "```")
		if endRel < 0 {
			break
		}
		bodyEnd := bodyStart + endRel
		value, e := orderedjson.Decode([]byte(strings.TrimSpace(raw[bodyStart:bodyEnd])))
		if e == nil && equal(value) {
			return start, bodyEnd + 3, true
		}
		from = bodyEnd + 3
	}
	for i := 0; i < len(raw); {
		rel := strings.IndexByte(raw[i:], '{')
		if rel < 0 {
			break
		}
		start := i + rel
		span, n, e := serdejson.DecodeFieldPrefix([]byte(raw[start:]), serdejson.Field{Kind: serdejson.Value})
		if e == nil {
			value, decodeError := orderedjson.Decode(span)
			if decodeError == nil {
				if equal(value) {
					return start, start + n, true
				}
				i = start + n
				continue
			}
		}
		i = start + 1
	}
	return 0, 0, false
}
