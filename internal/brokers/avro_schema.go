package brokers

import (
	"fmt"
	"otto/internal/orderedjson"
	"strconv"
	"strings"
)

// Apache permits an enum with no symbols. Hamba rejects it at construction.
// Substitute only its internal schema symbol list, retaining a side annotation
// so the datum reader still rejects every index with source bounds zero.
func normalizeAvroEmptyEnums(raw any) (any, bool) {
	switch v := raw.(type) {
	case []any:
		out := make([]any, len(v))
		changed := false
		for i, x := range v {
			var c bool
			out[i], c = normalizeAvroEmptyEnums(x)
			changed = changed || c
		}
		return out, changed
	case *orderedjson.Object:
		out := orderedjson.Clone(v).(*orderedjson.Object)
		changed := false
		typ, _ := v.Get("type")
		if typ == "enum" {
			if x, ok := v.Get("symbols"); ok {
				if list, ok := x.([]any); ok && len(list) == 0 {
					out.Set("symbols", []any{"_otto_empty_enum_compat"})
					changed = true
				}
			}
		}
		for _, key := range []string{"type", "items", "values"} {
			if x, ok := v.Get(key); ok {
				normalized, c := normalizeAvroEmptyEnums(x)
				if c {
					out.Set(key, normalized)
					changed = true
				}
			}
		}
		if typ == "record" || typ == "error" {
			if x, ok := v.Get("fields"); ok {
				if list, ok := x.([]any); ok {
					fields := make([]any, len(list))
					for i, x := range list {
						fields[i] = orderedjson.Clone(x)
						if field, ok := fields[i].(*orderedjson.Object); ok {
							if value, ok := field.Get("type"); ok {
								normalized, c := normalizeAvroEmptyEnums(value)
								if c {
									field.Set("type", normalized)
									changed = true
								}
							}
						}
					}
					out.Set("fields", fields)
				}
			}
		}
		return out, changed
	default:
		return raw, false
	}
}

func sourceAvroSchemaError(raw any, cause error) error {
	text := cause.Error()
	for _, pair := range [][2]string{{"avro: duplicate field name ", "Duplicate field name "}, {"avro: duplicate symbol ", "Duplicate enum symbol "}} {
		if strings.HasPrefix(text, pair[0]) {
			if value, e := strconv.Unquote(strings.TrimPrefix(text, pair[0])); e == nil {
				return fmt.Errorf("%s%s", pair[1], value)
			}
		}
	}
	switch text {
	case "avro: array must have an items key":
		return fmt.Errorf("No `items` in array")
	case "avro: map must have an values key":
		return fmt.Errorf("No `values` in map")
	case "avro: union type must be unique":
		if list, ok := raw.([]any); ok {
			seen := map[string]bool{}
			for _, x := range list {
				if name, ok := x.(string); ok {
					kind := map[string]string{"null": "Null", "boolean": "Boolean", "int": "Int", "long": "Long", "float": "Float", "double": "Double", "bytes": "Bytes", "string": "String"}[name]
					if kind != "" {
						if seen[kind] {
							return fmt.Errorf("Unions cannot contain duplicate types, found at least two %s", kind)
						}
						seen[kind] = true
					}
				}
			}
		}
	}
	return cause
}

// uuid::InvalidUuid::into_err runs only after parse failure. Keep its byte
// positions and precedence instead of exposing google/uuid's diagnostics.
func sourceUUIDError(text string) string {
	if len(text) == 0 || len(text) > 45 {
		return fmt.Sprintf("invalid length: found %d", len(text))
	}
	start, end := 0, len(text)
	wrapped := false
	if len(text) >= 2 && text[0] == '{' && text[len(text)-1] == '}' {
		start++
		end--
		wrapped = true
	} else if len(text) >= 9 && strings.EqualFold(text[:9], "urn:uuid:") {
		start = 9
		wrapped = true
	}
	bounds := []int{}
	for i, c := range text[start:end] {
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' {
			continue
		}
		if c == '-' {
			bounds = append(bounds, i)
			continue
		}
		return fmt.Sprintf("invalid character: found `%c` at %d", c, start+i)
	}
	if !wrapped && len(bounds) == 0 {
		return fmt.Sprintf("invalid length: found %d", len(text))
	}
	if len(bounds) != 4 {
		return fmt.Sprintf("invalid group count: expected 5, found %d", len(bounds)+1)
	}
	starts := [5]int{0, 9, 14, 19, 24}
	expected := [5]int{8, 4, 4, 4, 12}
	for i, b := range bounds {
		if b != starts[i+1]-1 {
			return fmt.Sprintf("invalid group length in group %d: expected %d, found %d", i, expected[i], b-starts[i])
		}
	}
	return fmt.Sprintf("invalid group length in group 4: expected 12, found %d", len(text)-24)
}
