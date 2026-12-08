package apiclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"otto/internal/sqlast"
	"reflect"
	"strconv"
	"strings"
)

type StepOutcome struct {
	Status     *uint16
	DurationMS int64
	Body       any
	BodyText   string
	Headers    any
}
type AssertionResult struct {
	Desc   string `json:"desc"`
	Passed bool   `json:"passed"`
	Actual any    `json:"actual"`
}

func stringField(m map[string]any, k, def string) string {
	if s, ok := m[k].(string); ok {
		return s
	}
	return def
}
func HeaderValue(headers any, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	values := []string{}
	if rows, ok := headers.([]any); ok {
		for _, row := range rows {
			if m, ok := row.(map[string]any); ok && strings.EqualFold(stringField(m, "key", ""), name) {
				if v, ok := m["value"].(string); ok {
					values = append(values, v)
				}
			}
		}
	}
	return strings.Join(values, ", "), len(values) > 0
}
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint16:
		return float64(n), true
	case json.Number:
		f, e := n.Float64()
		return f, e == nil
	case string:
		f, e := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, e == nil
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}
func looseEqual(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	if x, ok := number(a); ok {
		if y, ok := number(b); ok && math.Abs(x-y) < math.Nextafter(1, 2)-1 {
			return true
		}
	}
	return valueString(a) == valueString(b)
}
func contains(a, b any) bool {
	switch v := a.(type) {
	case string:
		return strings.Contains(v, valueString(b))
	case []any:
		for _, item := range v {
			if looseEqual(item, b) {
				return true
			}
		}
		return false
	case map[string]any:
		if _, ok := v[valueString(b)]; ok {
			return true
		}
		for _, item := range v {
			if looseEqual(item, b) {
				return true
			}
		}
		return false
	}
	return strings.Contains(valueString(a), valueString(b))
}
func valueLabel(v any) string {
	if s, ok := v.(string); ok {
		return `"` + s + `"`
	}
	return jsonText(v)
}
func actualLabel(v any) string {
	r := []rune(valueLabel(v))
	if len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return string(r)
}

// EvalAssertion keeps missing targets distinct from JSON null. Missing never
// satisfies ne (or any operator except not_exists).
func EvalAssertion(assertion map[string]any, o StepOutcome) AssertionResult {
	result, err := EvalAssertionWithMatcher(context.Background(), nil, assertion, o)
	if err != nil {
		result.Desc = err.Error()
	}
	return result
}

var ErrRegexUnavailable = errors.New("Rust regex matcher is not configured")

// EvalAssertionWithMatcher uses the shared syntax worker for matches. Source
// pattern errors are assertion failures; infrastructure failures propagate.
func EvalAssertionWithMatcher(ctx context.Context, matcher sqlast.RegexMatcher, assertion map[string]any, o StepOutcome) (AssertionResult, error) {
	var matchErr error
	result := evalAssertion(assertion, o, func(actual, expected any) (bool, string) {
		if matcher == nil {
			matchErr = ErrRegexUnavailable
			return false, ""
		}
		matched, err := matcher.IsMatch(ctx, valueString(expected), valueString(actual))
		var invalid *sqlast.RegexError
		if errors.As(err, &invalid) {
			return false, invalid.Message
		}
		if err != nil {
			matchErr = err
			return false, ""
		}
		return matched, ""
	})
	return result, matchErr
}
func evalAssertion(assertion map[string]any, o StepOutcome, matches func(any, any) (bool, string)) AssertionResult {
	kind, op, path := stringField(assertion, "kind", ""), stringField(assertion, "op", "eq"), stringField(assertion, "path", "")
	expected := assertion["value"]
	subject, missing := "", ""
	var actual any
	found := true
	switch kind {
	case "status":
		subject = "Status code"
		missing = "no response"
		if o.Status == nil {
			found = false
		} else {
			actual = *o.Status
		}
	case "duration_ms":
		subject = "Response time (ms)"
		missing = "no response"
		actual = o.DurationMS
	case "json_path":
		subject = path
		if subject == "" {
			subject = "$"
		}
		missing = "field missing"
		actual, found = JSONPath(o.Body, path)
	case "header":
		subject = "Header " + path
		missing = "header missing"
		actual, found = HeaderValue(o.Headers, path)
	case "body_text":
		subject = "Body"
		missing = "no body"
		actual = o.BodyText
	default:
		return AssertionResult{Desc: fmt.Sprintf("unknown assertion kind '%s'", kind)}
	}
	phrases := map[string]string{"eq": "equals", "ne": "does not equal", "contains": "contains", "lt": "is less than", "gt": "is greater than", "lte": "is at most", "gte": "is at least", "exists": "exists", "not_exists": "does not exist", "matches": "matches"}
	phrase, ok := phrases[op]
	if !ok {
		phrase = op + " (unknown operator)"
	}
	head := subject + " " + phrase
	if op != "exists" && op != "not_exists" {
		head += " " + valueLabel(expected)
	}
	if !found {
		return AssertionResult{Desc: head + ": " + missing, Passed: op == "not_exists"}
	}
	passed := false
	note := ""
	switch op {
	case "exists":
		passed = true
	case "not_exists":
	case "eq":
		passed = looseEqual(actual, expected)
	case "ne":
		passed = !looseEqual(actual, expected)
	case "contains":
		passed = contains(actual, expected)
	case "matches":
		passed, note = matches(actual, expected)
	case "lt", "gt", "lte", "gte":
		if a, ok := number(actual); ok {
			if b, ok := number(expected); ok {
				switch op {
				case "lt":
					passed = a < b
				case "gt":
					passed = a > b
				case "lte":
					passed = a <= b
				case "gte":
					passed = a >= b
				}
			}
		}
	}
	desc := head + ": got " + actualLabel(actual)
	if note != "" {
		desc = head + ": " + note
	}
	return AssertionResult{Desc: desc, Passed: passed, Actual: actual}
}
