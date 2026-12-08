// Package handovertext preserves the source handover context and prompt format.
package handovertext

import (
	"encoding/json"
	"otto/internal/serdejson"
	"otto/internal/textutil"
	"strings"
	"unicode"
	"unicode/utf8"
)

const ContextCap = 24000

// TailCap uses the source byte limit, advancing to a UTF8 boundary after trimming.
func TailCap(s string, cap int) string {
	if len(s) <= cap {
		return s
	}
	start := len(s) - cap
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return "…(earlier context trimmed)\n" + s[start:]
}
func StripANSI(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}
		return -1
	}, textutil.StripANSI(s))
}
func TranscriptDigest(jsonl string, cap int) string {
	var out strings.Builder
	for _, line := range strings.Split(jsonl, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		raw, e := serdejson.ParseValue([]byte(line))
		if e != nil {
			continue
		}
		var row map[string]json.RawMessage
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		var msg map[string]json.RawMessage
		if json.Unmarshal(row["message"], &msg) != nil {
			continue
		}
		var role string
		json.Unmarshal(msg["role"], &role)
		if role != "user" && role != "assistant" {
			continue
		}
		var text string
		tools := []string{}
		if json.Unmarshal(msg["content"], &text) != nil {
			var blocks []json.RawMessage
			if json.Unmarshal(msg["content"], &blocks) == nil {
				for _, rawBlock := range blocks {
					var block map[string]json.RawMessage
					if json.Unmarshal(rawBlock, &block) != nil {
						continue
					}
					var kind string
					json.Unmarshal(block["type"], &kind)
					if kind == "text" {
						var t string
						if json.Unmarshal(block["text"], &t) == nil && t != "" {
							if text != "" {
								text += "\n"
							}
							text += t
						}
					} else if kind == "tool_use" {
						var n string
						if json.Unmarshal(block["name"], &n) == nil && string(block["name"]) != "null" {
							tools = append(tools, n)
						}
					}
				}
			}
		}
		text = strings.TrimSpace(text)
		if text != "" {
			if role == "user" {
				out.WriteString("USER: ")
			} else {
				out.WriteString("ASSISTANT: ")
			}
			out.WriteString(text)
			out.WriteByte('\n')
		}
		if len(tools) > 0 {
			out.WriteString("  [tools: ")
			out.WriteString(strings.Join(tools, ", "))
			out.WriteString("]\n")
		}
	}
	return TailCap(out.String(), cap)
}
func SummaryPrompt(context, focus string) string {
	p := "You are writing a concise handover brief so a DIFFERENT coding agent can take over an in-progress task with full context. Below is a digest of the previous agent's work in this workspace, plus the repo's git state.\n\nWrite a tight, skimmable brief using short markdown sections:\n- **Goal**: what we are ultimately trying to achieve\n- **Done**: what has already been completed or decided\n- **Next**: what remains, with the immediate next step first\n- **Key files & commands**: paths, functions, and commands that matter\n- **Gotchas**: pitfalls, constraints, and approaches that did not work\n\nBe specific (name real files/identifiers). Output ONLY the brief — no preamble, no sign-off.\n"
	if strings.TrimSpace(focus) != "" {
		p += "\nThe user said the next agent should prioritize: " + strings.TrimSpace(focus) + "\nWeight the brief toward that.\n"
	}
	return p + "\n=== PREVIOUS AGENT WORK (digest) ===\n" + context
}
func FallbackBrief(context string) string {
	return "(Automatic summary was unavailable — raw recent context from the previous agent follows.)\n\n" + TailCap(context, 8000)
}
func ComposePrompt(provider, brief, focus string) string {
	p := strings.ReplaceAll("You are taking over an in-progress task from another agent ({source_provider}) working in this same workspace. Read the handover brief below, then continue the work.\n\n", "{source_provider}", provider)
	if strings.TrimSpace(brief) != "" {
		p += "=== HANDOVER BRIEF ===\n" + strings.TrimSpace(brief) + "\n\n"
	}
	if strings.TrimSpace(focus) != "" {
		p += "=== WHAT TO FOCUS ON (from the user — prioritize this) ===\n" + strings.TrimSpace(focus) + "\n\n"
	}
	return p + "Begin by briefly confirming your understanding of the current state and your plan, then proceed."
}
