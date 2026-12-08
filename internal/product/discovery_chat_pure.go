package product

import (
	"fmt"
	"strings"

	"otto/internal/orderedjson"
	"otto/internal/productrepo"
	"otto/internal/textutil"
)

const discoveryContextBudget = 24000
const discoveryAttachmentInlineCap = 4000
const discoveryReportBudget = 4000

type discoveryContextAttachment struct {
	Filename, Mime, Path string
	Inline               *string
}

func discoverySessionLinkChanged(previous *string, actual string) bool {
	return previous == nil || *previous != actual
}
func discoveryTruncate(text string, max int) string {
	return textutil.ClipCharsWith(text, max, "\n…[truncated]")
}
func discoveryTextMockup(mime, filename string) bool {
	m, f := strings.ToLower(mime), strings.ToLower(filename)
	return m == "text/vnd.mermaid" || m == "text/html" || m == "text/markdown" || m == "text/plain" || strings.HasSuffix(f, ".mmd") || strings.HasSuffix(f, ".md")
}
func formatDiscoveryContext(title, body string, attachments []discoveryContextAttachment, discovery *string, questions, notes []string) string {
	var s strings.Builder
	fmt.Fprintf(&s, "## Latest version\n# %s\n\n%s\n\n", title, body)
	if len(attachments) > 0 {
		s.WriteString("## Mockups & attachments\n")
		for _, a := range attachments {
			fmt.Fprintf(&s, "- %s (%s) at %s\n", a.Filename, a.Mime, a.Path)
			if a.Inline != nil {
				fmt.Fprintf(&s, "```\n%s\n```\n", *a.Inline)
			}
		}
		s.WriteByte('\n')
	}
	if discovery != nil {
		fmt.Fprintf(&s, "## Discovery findings\n%s\n\n", discoveryTruncate(*discovery, discoveryReportBudget))
	}
	if len(questions) > 0 {
		s.WriteString("## Open questions\n")
		for _, q := range questions {
			fmt.Fprintf(&s, "- %s\n", q)
		}
		s.WriteByte('\n')
	}
	if len(notes) > 0 {
		s.WriteString("## Notes\n")
		for _, n := range notes {
			fmt.Fprintf(&s, "- %s\n", n)
		}
		s.WriteByte('\n')
	}
	return discoveryTruncate(s.String(), discoveryContextBudget)
}
func buildDiscoveryChatPrompt(context string, history []productrepo.DiscoveryChatMessage, message string) string {
	var s strings.Builder
	s.WriteString(discoveryChatInstructions)
	if strings.TrimSpace(context) != "" {
		fmt.Fprintf(&s, "# Context\n%s\n", context)
	}
	if len(history) > 1 {
		s.WriteString("## Conversation so far\n")
		for _, m := range history[:len(history)-1] {
			who := "User"
			if m.Role == "agent" {
				who = "Assistant"
			}
			fmt.Fprintf(&s, "%s: %s\n", who, m.Body)
		}
		s.WriteByte('\n')
	}
	fmt.Fprintf(&s, "## New message\nUser: %s\n", message)
	return s.String()
}
func discoveryValueGet(value any, key string) any {
	if o, ok := value.(*orderedjson.Object); ok {
		v, _ := o.Get(key)
		return v
	}
	return nil
}
func discoveryValueString(value any) (string, bool) { s, ok := value.(string); return s, ok }
func discoveryStringOr(value any, fallback string) string {
	if s, ok := value.(string); ok {
		return s
	}
	return fallback
}
func discoveryValueFirst(value any, keys ...string) any {
	o, ok := value.(*orderedjson.Object)
	if !ok {
		return nil
	}
	for _, k := range keys {
		if v, present := o.Get(k); present {
			return v
		}
	}
	return nil
}
func discoveryCanvasDoc(action any, title string) *orderedjson.Object {
	source, ok := discoveryValueString(discoveryValueGet(action, "mermaid"))
	if !ok {
		nodes, _ := discoveryValueGet(action, "nodes").([]any)
		edges, _ := discoveryValueGet(action, "edges").([]any)
		source = discoveryMermaidNodes(nodes, edges)
	}
	doc := orderedjson.New()
	doc.Set("type", "otto-canvas")
	doc.Set("version", 1)
	doc.Set("format", "mermaid")
	doc.Set("title", title)
	doc.Set("source", source)
	return doc
}
func discoveryMermaidNodes(nodes, edges []any) string {
	safeID := func(raw string) string {
		var s strings.Builder
		for _, r := range raw {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				s.WriteRune(r)
			} else {
				s.WriteByte('_')
			}
		}
		if s.Len() == 0 {
			return "n"
		}
		return s.String()
	}
	var out strings.Builder
	out.WriteString("flowchart TD\n")
	for i, n := range nodes {
		id := fmt.Sprintf("n%d", i)
		if raw, ok := discoveryValueString(discoveryValueGet(n, "id")); ok {
			id = safeID(raw)
		}
		label := discoveryStringOr(discoveryValueFirst(n, "label", "title", "text"), id)
		fmt.Fprintf(&out, "  %s[\"%s\"]\n", id, strings.ReplaceAll(label, "\"", "'"))
	}
	for _, e := range edges {
		from, fromOK := discoveryValueString(discoveryValueFirst(e, "from", "source"))
		to, toOK := discoveryValueString(discoveryValueFirst(e, "to", "target"))
		if fromOK && toOK {
			fmt.Fprintf(&out, "  %s --> %s\n", safeID(from), safeID(to))
		}
	}
	return out.String()
}

// Exact pinned chat.rs build_chat_prompt literal; continuation indentation removed by Rust.
const discoveryChatInstructions = "OTTO_TASK: discovery_chat\nYou are a product discovery partner. The user may have NOTHING written yet — help them research, ask the right questions, surface edge cases, and shape a story. Be concrete and use the context below (their draft, mockups, discovery notes). Reply conversationally in markdown. When useful, ALSO emit a SINGLE fenced ```json block with an `actions` array to propose concrete next steps. Supported actions (never auto-applied — the user approves each):\n{\"actions\":[\n{\"type\":\"apply_draft\",\"title\":\"…\",\"body_md\":\"full story markdown\"},\n{\"type\":\"add_questions\",\"questions\":[{\"text\":\"…\",\"rationale\":\"…\",\"category\":\"…\"}]},\n{\"type\":\"add_notes\",\"notes\":[{\"body\":\"…\"}]},\n{\"type\":\"create_canvas\",\"title\":\"…\",\"mermaid\":\"sequenceDiagram…\"}\n]}\nOmit the json block entirely when you have no concrete proposal.\n\n"
