// Package automation evaluates the declared checks and extracts for one HTTP step.
package automation

import (
	"encoding/json"
	"errors"
	"strings"
)

type step struct {
	assertions []any
	extract    []any
	status     any
	duration   any
	body       any
	bodyText   string
	headers    []any
}

type Assertion struct {
	Desc   string `json:"desc"`
	Passed bool   `json:"passed"`
	Actual any    `json:"actual"`
}

type Result struct {
	Assertions []Assertion `json:"assertions"`
	Updates    object      `json:"updates"`
	Misses     []string    `json:"misses"`
}

func Evaluate(frame json.RawMessage) (*Result, error) {
	in, err := readStep(frame)
	if err != nil {
		return nil, err
	}
	for _, row := range in.assertions {
		if objectString(row, "op") == "matches" {
			return nil, errors.New("automation step requires the host regex engine")
		}
	}
	result := &Result{
		Assertions: make([]Assertion, 0, len(in.assertions)),
		Updates:    object{values: make(map[string]any)},
		Misses:     make([]string, 0),
	}
	for _, row := range in.assertions {
		result.Assertions = append(result.Assertions, check(row, &in))
	}
	for _, row := range in.extract {
		variable := objectString(row, "var")
		if variable == "" {
			continue
		}
		path := objectString(row, "path")
		trimmed := strings.TrimSpace(path)
		var value any
		var found bool
		switch {
		case trimmed == "status":
			value, found = status(&in)
		case strings.HasPrefix(trimmed, "header:"):
			value, found = header(in.headers, strings.TrimPrefix(trimmed, "header:"))
		default:
			value, found = jsonPath(in.body, path)
		}
		if found {
			result.Updates.insert(variable, value)
		} else {
			result.Misses = append(result.Misses, "Save {{"+variable+"}} from "+path+": not found")
		}
	}
	return result, nil
}

var operatorPhrase = map[string]string{
	"eq": "equals", "ne": "does not equal", "contains": "contains",
	"lt": "is less than", "gt": "is greater than", "lte": "is at most",
	"gte": "is at least", "exists": "exists", "not_exists": "does not exist",
}

func check(raw any, in *step) Assertion {
	row := fields(raw)
	kind, _ := row["kind"].(string)
	op, ok := row["op"].(string)
	if !ok {
		op = "eq"
	}
	path, _ := row["path"].(string)
	expected := row["value"]

	var subject, missing string
	var actual any
	var present bool
	switch kind {
	case "status":
		subject, missing = "Status code", "no response"
		actual, present = status(in)
	case "duration_ms":
		subject = "Response time (ms)"
		actual, present = in.duration, true
	case "json_path":
		subject, missing = path, "field missing"
		if subject == "" {
			subject = "$"
		}
		actual, present = jsonPath(in.body, path)
	case "header":
		subject, missing = "Header "+path, "header missing"
		actual, present = header(in.headers, path)
	case "body_text":
		subject = "Body"
		actual, present = in.bodyText, true
	default:
		return Assertion{Desc: "unknown assertion kind '" + kind + "'"}
	}

	phrase, known := operatorPhrase[op]
	if !known {
		phrase = op + " (unknown operator)"
	}
	desc := subject + " " + phrase
	if op != "exists" && op != "not_exists" {
		desc += " " + label(expected)
	}
	if !present {
		return Assertion{Desc: desc + ": " + missing, Passed: op == "not_exists"}
	}

	preview := actual
	if text, ok := actual.(string); ok {
		preview = truncate(text, 256)
	}
	// The native body-text fast path compares full strings for these three
	// operations. Its numeric comparisons work on the 256-character preview.
	comparison := actual
	if kind == "body_text" && op != "eq" && op != "ne" && op != "contains" {
		comparison = preview
	}
	shown := actual
	if kind == "body_text" {
		shown = preview
	}
	return Assertion{
		Desc:   desc + ": got " + truncate(label(shown), 120),
		Passed: compare(comparison, op, expected),
		Actual: preview,
	}
}

func status(in *step) (any, bool) {
	return in.status, in.status != nil
}

func objectString(object any, name string) string {
	value, _ := fields(object)[name].(string)
	return value
}

func header(rows []any, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	var matches []string
	for _, row := range rows {
		fields := fields(row)
		key, keyOK := fields["key"].(string)
		value, valueOK := fields["value"].(string)
		if keyOK && valueOK && asciiFold(key, name) {
			matches = append(matches, value)
		}
	}
	return strings.Join(matches, ", "), len(matches) > 0
}

func asciiFold(a, b string) bool {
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

func truncate(s string, limit int) string {
	for i := range s {
		if limit == 0 {
			return s[:i] + "…"
		}
		limit--
	}
	return s
}
