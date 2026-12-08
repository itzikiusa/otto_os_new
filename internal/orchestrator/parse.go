package orchestrator

import (
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strings"
)

const MaxActions = 10
const MaxSpawnCount = 8

func matchingBracket(text string, open int) (int, bool) {
	depth := 0
	quoted, escaped := false, false
	for i := open; i < len(text); i++ {
		b := text[i]
		if quoted {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				quoted = false
			}
			continue
		}
		switch b {
		case '"':
			quoted = true
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}
func jsonArrays(text string) []string {
	var arrays []string
	for i := 0; i < len(text); i++ {
		if text[i] != '[' {
			continue
		}
		if end, ok := matchingBracket(text, i); ok {
			candidate := text[i : end+1]
			if _, e := serdejson.ParseValue([]byte(candidate)); e == nil {
				arrays = append(arrays, candidate)
				i = end
			}
		}
	}
	return arrays
}
func FindJSONArray(text string) (string, bool) {
	arrays := jsonArrays(text)
	if len(arrays) == 0 {
		return "", false
	}
	return arrays[0], true
}
func ParsePlan(text string) (ActionPlan, error) {
	var candidates []string
	blocks := strings.Split(text, "```")
	for i := 1; i < len(blocks); i += 2 {
		lang, body, ok := strings.Cut(blocks[i], "\n")
		if ok && strings.EqualFold(strings.TrimSpace(lang), "json") {
			candidates = append(candidates, strings.TrimSpace(body))
		}
	}
	candidates = append(candidates, jsonArrays(text)...)
	var firstErr error
	for _, candidate := range candidates {
		var plan ActionPlan
		e := json.Unmarshal([]byte(candidate), &plan)
		if e == nil && strings.TrimSpace(candidate) == "null" {
			e = fmt.Errorf("invalid type: null, expected a sequence")
		}
		if e == nil && len(plan) > 0 {
			return plan, nil
		}
		if firstErr == nil {
			if e == nil {
				e = fmt.Errorf("the plan has no actions")
			}
			firstErr = e
		}
	}
	if firstErr != nil {
		message := firstErr.Error()
		var source *serdejson.Error
		if errors.As(firstErr, &source) {
			message = source.Plain()
		}
		return nil, core.Error{Kind: core.Invalid, Detail: "action plan does not match schema: " + message}
	}
	return nil, core.Error{Kind: core.Invalid, Detail: "no JSON action array found in model output"}
}
func invalid(format string, args ...any) error {
	return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf(format, args...)}
}
func ValidatePlan(plan ActionPlan, ctx Context, allowed []string) error {
	if len(plan) == 0 || len(plan) > MaxActions {
		return invalid("plan must contain between 1 and %d actions (got %d)", MaxActions, len(plan))
	}
	for i, a := range plan {
		switch a.Kind {
		case SpawnSessions:
			found := false
			for _, p := range allowed {
				if p == a.Provider {
					found = true
					break
				}
			}
			if !found {
				return invalid("action %d: unknown provider '%s'", i, a.Provider)
			}
			if a.Count == 0 {
				return invalid("action %d: count must be >= 1", i)
			}
			if a.Count > MaxSpawnCount {
				return invalid("action %d: count must be <= %d (got %d)", i, MaxSpawnCount, a.Count)
			}
		case Broadcast:
			if a.Text == "" {
				return invalid("action %d: empty broadcast text", i)
			}
		case OpenConnection:
			found := false
			for _, c := range ctx.Connections {
				if c.ID == a.ConnectionID {
					found = true
					break
				}
			}
			if !found {
				return invalid("action %d: unknown connection id '%s'", i, a.ConnectionID)
			}
		case RunCommand:
			found := false
			for _, s := range ctx.Sessions {
				if s.ID == a.SessionID {
					found = true
					break
				}
			}
			if !found {
				return invalid("action %d: unknown session id '%s'", i, a.SessionID)
			}
			if a.Text == "" {
				return invalid("action %d: empty command text", i)
			}
		default:
			return invalid("action %d: unknown action '%s'", i, a.Kind)
		}
	}
	return nil
}
