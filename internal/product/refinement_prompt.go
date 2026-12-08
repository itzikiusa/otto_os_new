package product

import (
	"fmt"
	"otto/internal/productrepo"
	"otto/internal/textutil"
	"strings"
)

const RefinementHistoryCap = 40
const refinementDiscoveryBudget = 1600

func BuildRefinementPrompt(title, body string, report *string, tasks, attachments []string, history []productrepo.RefinementMessage, message string) string {
	var s strings.Builder
	s.WriteString("You are refining a product story with the Product Owner. Improve clarity, completeness, acceptance criteria, and edge cases. When the PO asks for changes, produce an improved FULL story body. Respond ONLY as a single JSON object: {\"reply\": \"conversational reply to the PO\", \"updated_story_md\": \"full new story markdown, or null if no change this turn\", \"summary\": \"≤1 line of what changed, or null\"}.\n\n")
	fmt.Fprintf(&s, "## Current story\n# %s\n\n%s\n\n", title, body)
	if report != nil {
		s.WriteString("## Discovery findings\n")
		s.WriteString(textutil.ClipChars(*report, refinementDiscoveryBudget))
		s.WriteByte('\n')
		for _, task := range tasks {
			fmt.Fprintf(&s, "- %s\n", textutil.ClipChars(task, refinementDiscoveryBudget))
		}
		s.WriteByte('\n')
	}
	if len(attachments) > 0 {
		s.WriteString("## Attachments (open with your file tools)\n")
		s.WriteString(strings.Join(attachments, "\n"))
		s.WriteString("\n\n")
	}
	if len(history) > 0 {
		s.WriteString("## Conversation so far\n")
		for _, m := range history {
			who := "PO"
			if m.Role == "agent" {
				who = "Agent"
			}
			fmt.Fprintf(&s, "%s: %s\n", who, m.Body)
		}
		s.WriteByte('\n')
	}
	fmt.Fprintf(&s, "## New message from the PO\nPO: %s\n", message)
	return s.String()
}
func ParseRefinementTurn(raw string) (string, *string, *string) {
	value, ok := textutil.ExtractJSONWhere(raw, func(v any) bool {
		o, ok := v.(map[string]any)
		if !ok {
			return false
		}
		_, ok = o["reply"].(string)
		return ok
	})
	if !ok {
		return raw, nil, nil
	}
	o := value.(map[string]any)
	optional := func(key string) *string {
		v, ok := o[key].(string)
		if !ok || strings.TrimSpace(v) == "" {
			return nil
		}
		return &v
	}
	return o["reply"].(string), optional("updated_story_md"), optional("summary")
}
