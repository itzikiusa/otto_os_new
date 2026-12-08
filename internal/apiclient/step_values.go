package apiclient

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// A failed extraction keeps a previous chained value intact. A present JSON
// null is a successful extraction, distinguished by JSONPath's presence bit.
func applyExtractions(step map[string]any, outcome StepOutcome, vars map[string]any) []string {
	misses := []string{}
	entries, _ := step["extract"].([]any)
	for _, entry := range entries {
		object, _ := entry.(map[string]any)
		name := stringField(object, "var", "")
		path := stringField(object, "path", "")
		if name == "" {
			continue
		}
		var value any
		var found bool
		trimmed := strings.TrimSpace(path)
		if trimmed == "status" {
			if outcome.Status != nil {
				value, found = *outcome.Status, true
			}
		} else if header, ok := strings.CutPrefix(trimmed, "header:"); ok {
			value, found = HeaderValue(outcome.Headers, header)
		} else {
			value, found = JSONPath(outcome.Body, path)
		}
		if found {
			vars[name] = value
		} else {
			misses = append(misses, fmt.Sprintf("Save {{%s}} from %s: not found", name, path))
		}
	}
	return misses
}

// Source examines the fields actually sent after three-pass substitution, not
// disabled header rows or arbitrary metadata attached to a persisted request.
func unresolvedPlaceholders(exec ExecuteRequest, vars map[string]any) []string {
	missing := map[string]bool{}
	scan := func(text string) {
		rest := Substitute(text, vars)
		for {
			_, after, ok := strings.Cut(rest, "{{")
			if !ok {
				break
			}
			name, next, ok := strings.Cut(after, "}}")
			if !ok {
				break
			}
			name = strings.TrimSpace(name)
			ident := name != ""
			for _, r := range name {
				if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.Is(unicode.Other_Alphabetic, r) && !strings.ContainsRune("_-.$", r) {
					ident = false
					break
				}
			}
			if ident {
				missing[name] = true
			}
			rest = next
		}
	}
	var scanValue func(any)
	scanValue = func(value any) {
		switch v := value.(type) {
		case string:
			scan(v)
		case []any:
			for _, item := range v {
				scanValue(item)
			}
		case map[string]any:
			for _, item := range v {
				scanValue(item)
			}
		}
	}
	scan(exec.URL)
	for _, rows := range []any{exec.Query, exec.Headers} {
		for _, pair := range EnabledKV(rows) {
			scan(pair[0])
			scan(pair[1])
		}
	}
	if exec.BodyMode != "none" && exec.BodyMode != "" {
		body := exec.Body
		if exec.BodyMode == "form" {
			body = PercentDecode(body)
		}
		scan(body)
	}
	scanValue(exec.Auth)
	keys := make([]string, 0, len(missing))
	for key := range missing {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
