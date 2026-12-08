package workflows

import (
	"encoding/json"
	"fmt"
	"otto/internal/channelmodel"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"strings"
	"unicode/utf8"
)

// WorkflowChatTarget always uses the workflow's own integration authority.
// Origin workspace is untrusted metadata and cannot select another bot token.
type WorkflowChatTarget struct {
	WorkspaceID string
	Channel     channelmodel.Channel
	Chat        string
	Thread      *string
}

func ResolveWorkflowChatTarget(workflow Workflow, input json.RawMessage) *WorkflowChatTarget {
	fields := bindingFields(input)
	str := func(key string) *string {
		value, ok := stringSpec(fields, key)
		if !ok || value == "" {
			return nil
		}
		return &value
	}
	channel, chat, thread := str("channel"), str("chat"), str("thread")
	if override := str("result_chat"); override != nil {
		chat = override
		thread = str("result_thread")
		if overrideChannel := str("result_channel"); overrideChannel != nil {
			channel = overrideChannel
		}
	}
	if channel == nil || chat == nil || (*channel != "slack" && *channel != "telegram") {
		return nil
	}
	return &WorkflowChatTarget{WorkspaceID: workflow.WorkspaceID, Channel: channelmodel.Channel(*channel), Chat: *chat, Thread: thread}
}
func WorkflowReportable(kind string) bool {
	switch kind {
	case "manual_trigger", "log", "transform", "delay", "condition", "review_run":
		return false
	}
	return true
}
func workflowTruncateSentences(text string, max int) string {
	if utf8.RuneCountInString(text) <= max {
		return text
	}
	head := textutil.PrefixChars(text, max)
	cut := strings.LastIndexAny(head, ".!?\n")
	// Rust rfind returns a byte index, compared against the scalar budget /2.
	if cut >= max/2 {
		return strings.TrimSpace(head[:cut+1]) + "…"
	}
	return strings.TrimSpace(head) + "…"
}
func WorkflowBriefSummary(output json.RawMessage) *string {
	fields := bindingFields(output)
	for _, key := range []string{"reply", "analysis", "plan_md", "body_md", "summary", "note"} {
		if raw, ok := stringSpec(fields, key); ok {
			text := workflowTruncateSentences(strings.Join(strings.Fields(raw), " "), 700)
			if text == "" || text == "…" {
				return nil
			}
			return &text
		}
	}
	return nil
}

// BuildWorkflowRunSummary ports source build_run_summary; it does not redact or
// send. The actual delivery owner redacts both message and attachment afterward.
func BuildWorkflowRunSummary(workflow Workflow, states []NodeRunState, status RunStatus, proofPackID *string) (string, string) {
	emoji := "•"
	switch status {
	case RunSuccess:
		emoji = "✅"
	case RunError:
		emoji = "❌"
	case RunCanceled:
		emoji = "⏹"
	}
	succeeded, failed, skipped := 0, 0, 0
	var score *int64
	for _, state := range states {
		switch state.Status {
		case NodeSuccess:
			succeeded++
		case NodeError:
			failed++
		case NodeSkipped:
			skipped++
		}
		if score == nil {
			value, err := orderedjson.Decode(state.Output)
			if err == nil {
				if n, ok := reviewI64(reviewObjectGet(value, "score")); ok {
					score = &n
				}
			}
		}
	}
	counts := fmt.Sprintf("%d/%d steps ok · %d failed · %d skipped", succeeded, len(states), failed, skipped)
	scoreLine := ""
	if score != nil {
		scoreLine = fmt.Sprintf("\n*Review score:* %d/100", *score)
	}
	proofLine := ""
	if proofPackID != nil {
		proofLine = "\n*Proof pack:* `" + *proofPackID + "`"
	}
	brief := fmt.Sprintf("%s *%s* — %s\n%s%s%s\n_Full summary attached (summary.md)._", emoji, workflow.Name, status, counts, scoreLine, proofLine)
	var md strings.Builder
	fmt.Fprintf(&md, "# Workflow run — %s\n\n- **Status:** %s %s\n- **Steps:** %s\n", workflow.Name, emoji, status, counts)
	if score != nil {
		fmt.Fprintf(&md, "- **Review score:** %d/100\n", *score)
	}
	if proofPackID != nil {
		fmt.Fprintf(&md, "- **Proof pack:** `%s`\n", *proofPackID)
	}
	md.WriteString("\n## Steps\n\n")
	for i, state := range states {
		kind := state.NodeID
		for _, node := range workflow.Graph.Nodes {
			if node.ID == state.NodeID {
				kind = node.Kind
				if node.Name != "" {
					kind = node.Name + " (" + node.Kind + ")"
				}
				break
			}
		}
		duration := ""
		if state.DurationMS != nil {
			duration = fmt.Sprintf(" · %dms", *state.DurationMS)
		}
		attempts := ""
		if state.Attempts != nil && *state.Attempts > 1 {
			attempts = fmt.Sprintf(" · %d attempts", *state.Attempts)
		}
		fmt.Fprintf(&md, "%d. **%s** — %s%s%s\n", i+1, kind, state.Status, duration, attempts)
		if state.Error != nil {
			fmt.Fprintf(&md, "   - error: %s\n", textutil.ClipBytes(*state.Error, 300))
		}
		if len(state.Output) > 0 {
			peek, ok := stringSpec(bindingFields(state.Output), "reply")
			if !ok {
				peek, _ = valueWire(state.Output)
			}
			peek = textutil.ClipBytes(strings.TrimSpace(peek), 240)
			if peek != "" && peek != "null" {
				fmt.Fprintf(&md, "   - %s\n", strings.ReplaceAll(peek, "\n", " "))
			}
		}
	}
	return brief, md.String()
}
