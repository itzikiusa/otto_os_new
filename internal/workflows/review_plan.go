package workflows

import (
	"encoding/json"
	"fmt"
	"otto/internal/review"
	"strings"
)

// ResolveWorkflowReviewMode deliberately receives original run input, not the
// current node input whose run keys may have been replaced by preceding nodes.
func ResolveWorkflowReviewMode(runInput, params json.RawMessage) (*review.Mode, string) {
	for _, c := range []struct {
		raw         json.RawMessage
		key, source string
	}{{runInput, "review_mode", "run override"}, {params, "mode", "node"}} {
		if v, ok := stringSpec(bindingFields(c.raw), c.key); ok {
			if mode := review.ParseMode(v); mode != nil {
				return mode, c.source
			}
		}
	}
	return nil, ""
}

type WorkflowReviewCheck struct{ Name, Command string }

func ParseWorkflowReviewChecks(raw json.RawMessage) []WorkflowReviewCheck {
	var items []json.RawMessage
	_ = json.Unmarshal(raw, &items)
	out := []WorkflowReviewCheck{}
	for i, item := range items {
		var text string
		if json.Unmarshal(item, &text) == nil {
			if text = strings.TrimSpace(text); text != "" {
				out = append(out, WorkflowReviewCheck{fmt.Sprintf("check %d", i+1), text})
			}
			continue
		}
		p := bindingFields(item)
		cmd, ok := stringSpec(p, "cmd")
		cmd = strings.TrimSpace(cmd)
		if !ok || cmd == "" {
			continue
		}
		name, _ := stringSpec(p, "name")
		name = strings.TrimSpace(name)
		if name == "" {
			name = cmd
		}
		out = append(out, WorkflowReviewCheck{name, cmd})
	}
	return out
}
func WorkflowChecksReviewAgent(provider string, checks []WorkflowReviewCheck) review.AgentConfig {
	list := make([]string, 0, len(checks))
	for _, c := range checks {
		line := "- " + c.Command
		if c.Name != c.Command {
			line = "- " + c.Name + ": " + c.Command
		}
		list = append(list, line)
	}
	prompt := "You are a CI gate for this change. RUN EACH command below in the repository root (your current working directory) and capture its exit status and output. For any command that FAILS (non-zero exit), output one finding object {\"path\":\".\",\"line\":0,\"severity\":\"bug\",\"body\":\"check failed: <command>\\n<the last ~40 lines of its output>\"}. Do NOT output anything for a command that passes. Output ONLY a JSON array (no prose, no markdown fence); output [] when every command passes.\n\nCommands:\n" + strings.Join(list, "\n")
	return review.AgentConfig{Name: review.ChecksReviewerName, Provider: provider, Providers: []string{provider}, Model: "", Prompt: prompt, Skill: ""}
}
func WorkflowReviewCoverageComplete(row review.Review, allowSummaryFallback bool) bool {
	fallback := row.SummaryFallback != nil && *row.SummaryFallback && !allowSummaryFallback
	return review.RunComplete(row.Agents, fallback)
}
