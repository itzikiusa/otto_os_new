package uicommands

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

func get(v any, k string) (any, bool) {
	switch o := v.(type) {
	case *orderedjson.Object:
		return o.Get(k)
	case map[string]any:
		v, ok := o[k]
		return v, ok
	default:
		return nil, false
	}
}
func isObject(v any) bool {
	switch v.(type) {
	case *orderedjson.Object, map[string]any:
		return true
	}
	return false
}

// Ordered raw Value is authoritative. Map-shaped compatibility callers have
// already lost source order, so only those callers receive deterministic sort.
func each(v any, visit func(string, any) bool) {
	switch o := v.(type) {
	case *orderedjson.Object:
		o.Range(visit)
	case map[string]any:
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !visit(k, o[k]) {
				return
			}
		}
	}
}
func integer(v any) bool {
	switch n := v.(type) {
	case json.Number:
		if strings.ContainsAny(string(n), ".eE") {
			return false
		}
		if _, e := strconv.ParseInt(string(n), 10, 64); e == nil {
			return true
		}
		_, e := strconv.ParseUint(string(n), 10, 64)
		return e == nil
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	}
	return false
}
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, e := strconv.ParseFloat(string(n), 64)
		return f, e == nil
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case uint:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint32:
		return float64(n), true
	case int16:
		return float64(n), true
	case uint16:
		return float64(n), true
	case int8:
		return float64(n), true
	case uint8:
		return float64(n), true
	}
	return 0, false
}
func unsigned(v any) (uint64, bool) {
	if !integer(v) {
		return 0, false
	}
	switch n := v.(type) {
	case json.Number:
		u, e := strconv.ParseUint(string(n), 10, 64)
		return u, e == nil
	default:
		b, e := orderedjson.Marshal(v)
		if e != nil {
			return 0, false
		}
		u, e := strconv.ParseUint(string(b), 10, 64)
		return u, e == nil
	}
}
func typeOK(ty string, v any) bool {
	switch ty {
	case "object":
		return isObject(v)
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		return integer(v)
	case "number":
		_, ok := number(v)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "null":
		return v == nil
	default:
		return true
	}
}
func equal(a, b any) bool {
	if isObject(a) || isObject(b) {
		if !isObject(a) || !isObject(b) {
			return false
		}
		countA, countB := 0, 0
		ok := true
		each(a, func(k string, v any) bool {
			countA++
			other, exists := get(b, k)
			ok = ok && exists && equal(v, other)
			return true
		})
		each(b, func(string, any) bool { countB++; return true })
		return ok && countA == countB
	}
	if aa, ok := a.([]any); ok {
		bb, yes := b.([]any)
		if !yes || len(aa) != len(bb) {
			return false
		}
		for i, v := range aa {
			if !equal(v, bb[i]) {
				return false
			}
		}
		return true
	}
	if _, ok := number(a); ok {
		if _, yes := number(b); !yes || integer(a) != integer(b) {
			return false
		}
		if integer(a) {
			ar, _ := orderedjson.Marshal(a)
			br, _ := orderedjson.Marshal(b)
			return string(ar) == string(br)
		}
		af, _ := number(a)
		bf, _ := number(b)
		return af == bf
	}
	switch x := a.(type) {
	case nil:
		return b == nil
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	}
	return false
}
func ValidateArgs(schema, args any) error { return check(schema, args, "arguments") }
func check(schema, v any, at string) error {
	if ty, ok := get(schema, "type"); ok {
		if s, yes := ty.(string); yes && !typeOK(s, v) {
			return fmt.Errorf("%s must be of type %s", at, s)
		}
	}
	if allowed, _ := get(schema, "enum"); allowed != nil {
		if list, ok := allowed.([]any); ok {
			found := false
			display := []string{}
			for _, a := range list {
				found = found || equal(a, v)
				raw, _ := orderedjson.Marshal(a)
				display = append(display, string(raw))
			}
			if !found {
				return fmt.Errorf("%s must be one of: %s", at, strings.Join(display, ", "))
			}
		}
	}
	if n, ok := number(v); ok {
		if bound, _ := get(schema, "minimum"); bound != nil {
			if min, yes := number(bound); yes && n < min {
				return fmt.Errorf("%s must be ≥ %s", at, strconv.FormatFloat(min, 'f', -1, 64))
			}
		}
		if bound, _ := get(schema, "maximum"); bound != nil {
			if max, yes := number(bound); yes && n > max {
				return fmt.Errorf("%s must be ≤ %s", at, strconv.FormatFloat(max, 'f', -1, 64))
			}
		}
	}
	if s, ok := v.(string); ok {
		n := uint64(utf8.RuneCountInString(s))
		if bound, _ := get(schema, "minLength"); bound != nil {
			if min, yes := unsigned(bound); yes && n < min {
				return fmt.Errorf("%s must be at least %d characters", at, min)
			}
		}
		if bound, _ := get(schema, "maxLength"); bound != nil {
			if max, yes := unsigned(bound); yes && n > max {
				return fmt.Errorf("%s must be at most %d characters", at, max)
			}
		}
	}
	if list, ok := v.([]any); ok {
		n := uint64(len(list))
		if bound, _ := get(schema, "minItems"); bound != nil {
			if min, yes := unsigned(bound); yes && n < min {
				return fmt.Errorf("%s needs at least %d item(s)", at, min)
			}
		}
		if bound, _ := get(schema, "maxItems"); bound != nil {
			if max, yes := unsigned(bound); yes && n > max {
				return fmt.Errorf("%s takes at most %d item(s)", at, max)
			}
		}
		if sub, exists := get(schema, "items"); exists {
			for i, item := range list {
				if e := check(sub, item, fmt.Sprintf("%s[%d]", at, i)); e != nil {
					return e
				}
			}
		}
	}
	if isObject(v) {
		props, _ := get(schema, "properties")
		if required, _ := get(schema, "required"); required != nil {
			if list, ok := required.([]any); ok {
				for _, key := range list {
					if k, yes := key.(string); yes {
						if _, exists := get(v, k); !exists {
							return fmt.Errorf("missing required argument '%s'", k)
						}
					}
				}
			}
		}
		closed, _ := get(schema, "additionalProperties")
		var err error
		each(v, func(k string, x any) bool {
			if sub, exists := get(props, k); exists {
				err = check(sub, x, k)
			} else if closed == false {
				keys := []string{}
				each(props, func(k string, _ any) bool { keys = append(keys, k); return true })
				known := strings.Join(keys, ", ")
				if known == "" {
					known = "none"
				}
				err = fmt.Errorf("unknown argument '%s' (accepted: %s)", k, known)
			}
			return err == nil
		})
		return err
	}
	return nil
}
