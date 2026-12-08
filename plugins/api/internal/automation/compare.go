package automation

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var decimal = regexp.MustCompile(`(?i)^[+-]?(?:inf(?:inity)?|nan|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]+)?)$`)

func compare(actual any, op string, expected any) bool {
	switch op {
	case "exists":
		return true
	case "not_exists":
		return false
	case "eq":
		return looseEqual(actual, expected)
	case "ne":
		return !looseEqual(actual, expected)
	case "contains":
		return contains(actual, expected)
	case "lt", "gt", "lte", "gte":
		a, aok := number(actual)
		b, bok := number(expected)
		if aok && bok {
			switch op {
			case "lt":
				return a < b
			case "gt":
				return a > b
			case "lte":
				return a <= b
			case "gte":
				return a >= b
			}
		}
	}
	return false
}

func contains(actual, expected any) bool {
	switch v := actual.(type) {
	case []any:
		for _, item := range v {
			if looseEqual(item, expected) {
				return true
			}
		}
	case *object:
		if _, found := v.values[coerce(expected)]; found {
			return true
		}
		for _, item := range v.values {
			if looseEqual(item, expected) {
				return true
			}
		}
	default:
		return strings.Contains(coerce(actual), coerce(expected))
	}
	return false
}

func looseEqual(a, b any) bool {
	if equal(a, b) {
		return true
	}
	x, xok := number(a)
	y, yok := number(b)
	if xok && yok {
		return math.Abs(x-y) < math.Nextafter(1, 2)-1
	}
	return coerce(a) == coerce(b)
}

// The host preserves the integer and float variants even inside arrays and
// objects. Float spellings from the same native JSON encoder compare by value.
func equal(a, b any) bool {
	switch av := a.(type) {
	case nil:
		return b == nil
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case json.Number:
		bv, ok := b.(json.Number)
		if !ok {
			return false
		}
		if av == bv {
			return true
		}
		if strings.ContainsAny(string(av), ".eE") && strings.ContainsAny(string(bv), ".eE") {
			x, _ := av.Float64()
			y, _ := bv.Float64()
			return x == y
		}
	case []any:
		bv, ok := b.([]any)
		if ok && len(av) == len(bv) {
			for i, child := range av {
				if !equal(child, bv[i]) {
					return false
				}
			}
			return true
		}
	case *object:
		bv, ok := b.(*object)
		if ok && len(av.values) == len(bv.values) {
			for key, child := range av.values {
				value, found := bv.values[key]
				if !found || !equal(child, value) {
					return false
				}
			}
			return true
		}
	}
	return false
}

func number(v any) (float64, bool) {
	switch value := v.(type) {
	case json.Number:
		out, err := value.Float64()
		return out, err == nil
	case string:
		s := strings.TrimSpace(value)
		if !decimal.MatchString(s) {
			return 0, false
		}
		if strings.EqualFold(strings.TrimLeft(s, "+-"), "nan") {
			return math.NaN(), true
		}
		out, err := strconv.ParseFloat(s, 64)
		return out, err == nil || errors.Is(err, strconv.ErrRange)
	case bool:
		if value {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

func integer(n int64) json.Number {
	return json.Number(strconv.FormatInt(n, 10))
}

func coerce(v any) string {
	switch typed := v.(type) {
	case nil:
		return ""
	case string:
		return typed
	default:
		return nativeJSON(v)
	}
}

func label(v any) string {
	if s, ok := v.(string); ok {
		return "\"" + s + "\""
	}
	return nativeJSON(v)
}

// Match the host JSON form used in labels and loose string comparisons. Go
// escapes line/paragraph separators even with HTML escaping disabled.
func nativeJSON(v any) string {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	s := strings.TrimSuffix(out.String(), "\n")
	if !strings.Contains(s, "\\u202") {
		return s
	}
	var decoded strings.Builder
	for len(s) > 0 {
		next, tail, found := strings.Cut(s, "\\")
		decoded.WriteString(next)
		if !found || tail == "" {
			break
		}
		switch {
		case strings.HasPrefix(tail, "u2028"):
			decoded.WriteRune('\u2028')
			s = tail[5:]
		case strings.HasPrefix(tail, "u2029"):
			decoded.WriteRune('\u2029')
			s = tail[5:]
		default:
			decoded.WriteByte('\\')
			decoded.WriteByte(tail[0])
			s = tail[1:]
		}
	}
	return decoded.String()
}
