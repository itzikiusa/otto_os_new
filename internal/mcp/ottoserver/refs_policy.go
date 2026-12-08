// Package ottoserver composes the source outward MCP server's governed host
// operations. The catalog/policy literals remain in the pure outward package.
package ottoserver

import (
	"encoding/json"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"slices"
	"strings"
)

func field(value any, key string) any {
	switch object := value.(type) {
	case *orderedjson.Object:
		v, _ := object.Get(key)
		return v
	case map[string]any:
		return object[key]
	}
	return nil
}

// argumentText follows Value::String(trim nonempty) / Value::Number(to_string),
// including source integer versus floating point identity.
func argumentText(value any, key string) *string {
	raw := field(value, key)
	if text, ok := raw.(string); ok {
		text = strings.TrimSpace(text)
		if text != "" {
			return &text
		}
		return nil
	}
	switch raw.(type) {
	case json.Number, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		bytes, e := orderedjson.Marshal(raw)
		if e == nil {
			text := string(bytes)
			return &text
		}
	}
	return nil
}
func mustLearnWorkspace(tool string, pinned, forced bool) bool {
	return pinned || forced || outward.ToolIsDangerous(tool)
}
func refsNeedLookup(tool string, value any, pinned, forced bool) bool {
	workspace := argumentText(value, "workspace_id")
	if workspace != nil && !agentrefs.LooksLikeID(*workspace) {
		return true
	}
	learn := mustLearnWorkspace(tool, pinned, forced)
	for _, entry := range outward.RefArgs() {
		if entry.Tool != tool {
			continue
		}
		kind, ok := agentrefs.KindOf(entry.Kind)
		if !ok {
			continue
		}
		reference := argumentText(value, entry.Argument)
		if reference == nil {
			if kind.SoleDefault {
				return true
			}
		} else if !agentrefs.LooksLikeID(*reference) || ((learn || workspace != nil) && kind.Scope == agentrefs.Workspace) {
			return true
		}
	}
	if tool == "transition_issue" {
		if transition := argumentText(value, "transition_id"); transition != nil {
			for _, b := range []byte(*transition) {
				if b < '0' || b > '9' {
					return true
				}
			}
		}
	}
	for _, probe := range outward.PinProbes() {
		if probe.Tool == tool && (pinned || (learn && argumentText(value, probe.Argument) != nil)) {
			return true
		}
	}
	return false
}
func workspaceRulesNeverApply(tool string) bool {
	if outward.PinGlobal(tool) || slices.Contains(outward.PinUnverifiable(), tool) {
		return true
	}
	for _, entry := range outward.RefArgs() {
		if entry.Tool == tool {
			if kind, ok := agentrefs.KindOf(entry.Kind); ok && kind.Scope == agentrefs.Library {
				return true
			}
		}
	}
	return false
}
