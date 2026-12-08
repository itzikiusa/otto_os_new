package sessionnested

import (
	"encoding/json"
	"otto/internal/sessionmodel"
)

// EffectiveProvider is the shared source transcript/nudge resolution rule.
// Known first-class providers outrank stale nested metadata.
func EffectiveProvider(s sessionmodel.Session) string {
	switch s.Provider {
	case "claude", "codex", "agy":
		return s.Provider
	}
	if nested, ok := NestedProvider(s); ok {
		return nested
	}
	return s.Provider
}
func NestedProvider(s sessionmodel.Session) (string, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(s.Meta, &m) != nil {
		return "", false
	}
	var value string
	raw, ok := m["nested_provider"]
	if !ok || string(raw) == "null" || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}
