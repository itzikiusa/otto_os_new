package textutil

import "strings"

// ExtractJSONRawWhere visits the source JSON fence first, then balanced object
// spans in encounter order, retaining each candidate's exact interior bytes.
// It does not validate JSON: accept must enforce the caller's strict source
// value rules. Rejected fenced objects can be revisited by the fallback scan.
func ExtractJSONRawWhere(text string, accept func(string) bool) (string, bool) {
	if fence := strings.Index(text, "```json"); fence >= 0 {
		body := text[fence+len("```json"):]
		if end := strings.Index(body, "```"); end >= 0 {
			candidate := strings.TrimSpace(body[:end])
			if accept(candidate) {
				return candidate, true
			}
		}
	}
	var found string
	ok := false
	visitBalancedObjects(text, func(span string) bool {
		if accept(span) {
			found = span
			ok = true
			return false
		}
		return true
	})
	return found, ok
}
