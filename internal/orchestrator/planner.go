package orchestrator

import (
	"fmt"
	"otto/internal/rustdebug"
	"strings"
	"time"
)

const PlannerModel = "haiku"
const PlannerNoProgress = 120 * time.Second

func BuildPlanPrompt(text string, ctx Context) string {
	var prompt strings.Builder
	prompt.WriteString("You are the orchestrator of a development environment. Convert the user's instruction into a JSON action plan.\n\nWorkspace context:\nSessions:\n")
	if len(ctx.Sessions) == 0 {
		prompt.WriteString("  (none)\n")
	}
	for _, s := range ctx.Sessions {
		fmt.Fprintf(&prompt, "  - id=%s provider=%s title=%s status=%s\n", s.ID, s.Provider, rustdebug.Quote(s.Title), s.Status)
	}
	prompt.WriteString("Connections:\n")
	if len(ctx.Connections) == 0 {
		prompt.WriteString("  (none)\n")
	}
	for _, c := range ctx.Connections {
		fmt.Fprintf(&prompt, "  - id=%s name=%s kind=%s\n", c.ID, rustdebug.Quote(c.Name), c.Kind)
	}
	providers := ctx.AllowedProviders()
	for i, p := range providers {
		providers[i] = "\"" + p + "\""
	}
	fmt.Fprintf(&prompt, "\nRespond with ONLY a JSON array of 1 to 10 action objects, no prose, no markdown fences. Each object is tagged by a string field \"action\" with snake_case variant names. The exact schema (serde tag = \"action\"):\n- {\"action\":\"spawn_sessions\",\"provider\":%s,\"count\":<1-255>}\n- {\"action\":\"broadcast\",\"text\":\"<sent to every running agent session>\"}\n- {\"action\":\"open_connection\",\"connection_id\":\"<a connection id from the context>\"}\n- {\"action\":\"run_command\",\"session_id\":\"<a session id from the context>\",\"text\":\"<sent to that session>\"}\nOnly reference session/connection ids listed in the context. Use the EXACT provider name the user names (e.g. spawn a \"grok\" session when they say grok).\n", strings.Join(providers, "|"))
	if provider := strings.TrimSpace(ctx.DefaultProvider); provider != "" {
		fmt.Fprintf(&prompt, "When the user does not name a specific agent CLI, use \"%s\" as the provider for spawn_sessions.\n", provider)
	}
	prompt.WriteString("\nInstruction: ")
	prompt.WriteString(text)
	return prompt.String()
}
