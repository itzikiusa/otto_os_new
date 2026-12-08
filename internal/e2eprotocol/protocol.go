// Package e2eprotocol implements only the original explicit offline E2E protocol.
// It is never selected by a request, provider name, isolated manager, or fallback.
package e2eprotocol

import (
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"strings"
	"unicode"
)

// Enabled is the source otto_core::e2e::is_truthy predicate, captured by the host.
func Enabled(value string) bool {
	value = strings.TrimSpace(value)
	return value == "1" || strings.EqualFold(value, "true")
}

// Replies retain the pinned source's bytes (existing source-output corpus).
const discoveryReply = "Here's what I found from your draft and mockups. I drafted a story and a couple of questions to lock down.\n\n```json\n{\n  \"actions\": [\n    {\n      \"type\": \"apply_draft\",\n      \"title\": \"E2E Discovery Story\",\n      \"body_md\": \"## Summary\\nAs a user, I want X so that Y.\\n\\n## Acceptance\\n- [ ] does X\"\n    },\n    {\n      \"type\": \"add_questions\",\n      \"questions\": [\n        {\n          \"text\": \"What is the expected latency SLA?\",\n          \"rationale\": \"non-functional\",\n          \"category\": \"nfr\"\n        },\n        {\n          \"text\": \"Which user roles can access this?\",\n          \"rationale\": \"auth\",\n          \"category\": \"security\"\n        }\n      ]\n    }\n  ]\n}\n```"
const canvasMermaidReply = "Here is the order flow you described, with a validation decision and a reject path.\n\n```mermaid\nflowchart TD\nA([\"🚀 Start\"]) --> B{\"❓ Valid?\"}\nB -->|yes| C[\"⚙️ Process order\"]\nB -->|no| D[\"❌ Reject\"]\nC --> E([\"✅ Done\"])\nclassDef start fill:#dcfce7,stroke:#16a34a,color:#064e3b;\nclassDef error fill:#fee2e2,stroke:#dc2626,color:#7f1d1d;\nclass A,E start;\nclass D error;\n```"
const canvasD2Reply = "Drew the order flow in D2 with a validation decision.\n\n```d2\ndirection: right\nstart: \"🚀 Start\" { style.fill: \"#dcfce7\" }\nvalid: \"❓ Valid?\" { shape: diamond }\nprocess: \"⚙️ Process order\"\nreject: \"❌ Reject\" { style.fill: \"#fee2e2\" }\nstart -> valid\nvalid -> process: yes\nvalid -> reject: no\n```"
const canvasExcalidrawReply = "Drew the order flow as Excalidraw shapes with a validation decision.\n\n```json\n{\"type\":\"excalidraw\",\"elements\":[{\"type\":\"rectangle\",\"id\":\"a\",\"x\":40,\"y\":40,\"width\":160,\"height\":60,\"backgroundColor\":\"#dcfce7\",\"strokeColor\":\"#16a34a\",\"label\":{\"text\":\"🚀 Start\"}},{\"type\":\"diamond\",\"id\":\"b\",\"x\":40,\"y\":160,\"width\":180,\"height\":80,\"backgroundColor\":\"#fef9c3\",\"strokeColor\":\"#ca8a04\",\"label\":{\"text\":\"❓ Valid?\"}},{\"type\":\"rectangle\",\"id\":\"c\",\"x\":300,\"y\":160,\"width\":160,\"height\":60,\"backgroundColor\":\"#eef2ff\",\"strokeColor\":\"#6366f1\",\"label\":{\"text\":\"⚙️ Process\"}},{\"type\":\"rectangle\",\"id\":\"d\",\"x\":40,\"y\":300,\"width\":160,\"height\":60,\"backgroundColor\":\"#fee2e2\",\"strokeColor\":\"#dc2626\",\"label\":{\"text\":\"❌ Reject\"}},{\"type\":\"arrow\",\"id\":\"e1\",\"start\":{\"id\":\"a\"},\"end\":{\"id\":\"b\"}},{\"type\":\"arrow\",\"id\":\"e2\",\"start\":{\"id\":\"b\"},\"end\":{\"id\":\"c\"},\"label\":{\"text\":\"yes\"}},{\"type\":\"arrow\",\"id\":\"e3\",\"start\":{\"id\":\"b\"},\"end\":{\"id\":\"d\"},\"label\":{\"text\":\"no\"}}]}\n```"
const mockupHTMLReply = "Built a settings-page mockup.\n\n```html\n<!doctype html><html><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>E2E mockup</title><style>body{font:15px/1.5 system-ui;padding:32px;color:#0f172a;background:#f8fafc}.card{max-width:520px;margin:0 auto;background:#fff;border:1px solid #e2e8f0;border-radius:12px;padding:24px}h1{font-size:20px;margin:0 0 16px}</style></head><body><div class=\"card\"><h1>E2E mockup — Settings</h1><p>Notifications, security, and billing for the account.</p></div></body></html>\n```"
const mockupMermaidReply = "Drew the flow as a Mermaid diagram.\n\n```mermaid\nflowchart TD\nA([\"Open settings\"]) --> B[\"Edit profile\"]\nB --> C([\"Saved\"])\n```"
const dbReply = "Grouped player counts by brand.\n\n```sql\nSELECT brand_id, COUNT(*) AS players FROM player_details GROUP BY brand_id ORDER BY players DESC\n```"
const scheduledReply = "# Processed-ticket follow-up review\n\nReviewed: 1\nNew post-triage comments: 1\nImprovements: No durable skill/memory improvements needed\nTerminal/no-refetch: 0\n\n---\n\n## Details\n\n- TICKET-1 — one new comment since triage; re-analyzed, no action needed.\n"
const designHTMLReply = "Built the screen.\n\n```html\n<!doctype html><html><head><meta charset=\"utf-8\"><title>E2E design</title></head><body><h1>E2E design</h1><p>Drawn by the offline stub.</p></body></html>\n```"
const designMermaidReply = "Drew the flow.\n\n```mermaid\nflowchart TD\n  A[E2E design] --> B[Done]\n```"
const designSceneReply = "Blocked out the scene.\n\n```json\n{\"type\":\"otto-scene3d\",\"version\":1,\"objects\":[{\"id\":\"e2e_box\",\"type\":\"box\",\"name\":\"E2E design\"}],\"lights\":[],\"groups\":[]}\n```"
const designCritiqueReply = "Top finding: the primary action lacks contrast."

// Reply preserves source contains/format precedence, including the generic OK.
func Reply(prompt string) string {
	switch {
	case strings.Contains(prompt, "OTTO_TASK: discovery_chat"):
		return discoveryReply
	case strings.Contains(prompt, "OTTO_TASK: canvas_assist"):
		if strings.Contains(prompt, "canvas.d2") || strings.Contains(prompt, "D2 file") {
			return canvasD2Reply
		}
		if strings.Contains(prompt, "canvas.json") || strings.Contains(prompt, "EXCALIDRAW canvas") {
			return canvasExcalidrawReply
		}
		return canvasMermaidReply
	case strings.Contains(prompt, "OTTO_TASK: mockup_assist"):
		if strings.Contains(prompt, "mockup.html") || strings.Contains(prompt, "HTML mockup") {
			return mockupHTMLReply
		}
		return mockupMermaidReply
	case strings.Contains(prompt, "OTTO_TASK: design_assist"):
		cite := ""
		if strings.Contains(prompt, "\n[R1] ") {
			cite = " (layout rhythm from [R1])"
		}
		if strings.Contains(prompt, "MODE: critique") {
			return strings.Replace(designCritiqueReply, "contrast.", "contrast"+cite+".", 1)
		}
		if strings.Contains(prompt, "`design.html`") {
			return strings.Replace(designHTMLReply, "Built the screen.", "Built the screen"+cite+".", 1)
		}
		if strings.Contains(prompt, "`design.mmd`") || strings.Contains(prompt, "`source.mmd`") {
			return strings.Replace(designMermaidReply, "Drew the flow.", "Drew the flow"+cite+".", 1)
		}
		if strings.Contains(prompt, "`scene.json`") {
			return strings.Replace(designSceneReply, "Blocked out the scene.", "Blocked out the scene"+cite+".", 1)
		}
		return "No change" + cite + "."
	case strings.Contains(prompt, "OTTO_TASK: db_assist"):
		return dbReply
	case strings.Contains(prompt, "OTTO_TASK: scheduled_task"):
		return scheduledReply
	}
	if strings.Contains(prompt, "spawn_sessions") {
		if plan, ok := spawnPlan(prompt); ok {
			return plan
		}
	}
	return "OK"
}
func spawnPlan(prompt string) (string, bool) {
	const marker = `"provider":`
	at := strings.Index(prompt, marker)
	if at < 0 {
		return "", false
	}
	segment := prompt[at+len(marker):]
	if end := strings.Index(segment, `,"count"`); end >= 0 {
		segment = segment[:end]
	}
	instruction := ""
	if at := strings.LastIndex(prompt, "Instruction: "); at >= 0 {
		instruction = cases.Lower(language.Und).String(prompt[at+len("Instruction: "):])
	}
	words := strings.FieldsFunc(instruction, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Other_Alphabetic, r))
	})
	for _, candidate := range strings.Split(segment, "|") {
		candidate = strings.TrimSpace(strings.Trim(strings.TrimSpace(candidate), `"`))
		if candidate == "" {
			continue
		}
		for _, word := range words {
			if word == candidate {
				return `[{"action":"spawn_sessions","provider":"` + candidate + `","count":1}]`, true
			}
		}
	}
	return "", false
}
