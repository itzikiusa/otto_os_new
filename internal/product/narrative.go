package product

import (
	"fmt"
	"otto/internal/productrepo"
	"strings"
)

func BuildImproveNarrativeFromTests(story productrepo.ProductStory, cases []productrepo.ProductTestcase) string {
	var out strings.Builder
	out.WriteString("# Test-Case Skill Improvement Signal\n\nThe Product Owner has reviewed the generated test cases for the following story. Reflect on the story-test-cases skill and how it can be improved based on the PO's feedback (what was changed, rejected, or approved).\n\n## Story\n\n**Title:** " + story.Title + "\n**Source:** " + story.SourceKind + " / " + story.SourceKey + "\n**Stage:** " + story.Stage + "\n\n")
	if len(cases) == 0 {
		out.WriteString("## Test Cases\n\n(none)\n")
		return out.String()
	}
	out.WriteString("## Test Cases\n\n")
	approved, changed := 0, 0
	for _, c := range cases {
		note := ""
		if c.ReviewNote != nil {
			note = strings.TrimSpace(*c.ReviewNote)
		}
		out.WriteString("### ")
		if c.Status == "changes_requested" || note != "" {
			out.WriteString("[FEEDBACK] ")
		}
		out.WriteString(c.Title + "\n- **Category:** " + c.Category + "\n- **Priority:** " + c.Priority + "\n- **Status:** " + c.Status + "\n")
		if note != "" {
			out.WriteString("- **PO Review Note:** " + note + "\n")
		}
		if c.Status == "changes_requested" {
			changed++
			out.WriteString("  *(PO requested changes — consider what generated this case and what should be improved in the skill to avoid this outcome.)*\n")
		}
		if c.Status == "approved" {
			approved++
		}
		out.WriteByte('\n')
	}
	fmt.Fprintf(&out, "## Summary\n\n%d case(s) total: %d approved, %d with changes requested.\n", len(cases), approved, changed)
	return out.String()
}
func BuildImproveNarrativeFromClarifications(story productrepo.ProductStory, questions []productrepo.ProductQuestion, notes []productrepo.ProductNote) string {
	var out strings.Builder
	out.WriteString("# Clarifying-Questions Skill Improvement Signal\n\nThe following answered questions and internal notes were captured for this story. Use them to improve the clarifying-questions and po-story-overview skills — what kinds of questions were useful, what gaps they uncovered, and what notes the team found important enough to record.\n\n## Story\n\n**Title:** " + story.Title + "\n**Source:** " + story.SourceKind + " / " + story.SourceKey + "\n\n## Answered Questions\n\n")
	answered := 0
	for _, q := range questions {
		if q.Status != "answered" {
			continue
		}
		answered++
		out.WriteString("**Q:** " + q.Text + "\n")
		if q.Answer != nil {
			if answer := strings.TrimSpace(*q.Answer); answer != "" {
				out.WriteString("**A:** " + answer + "\n")
			}
		}
		if q.Category != "" && q.Category != "general" {
			out.WriteString("**Category:** " + q.Category + "\n")
		}
		out.WriteByte('\n')
	}
	if answered == 0 {
		out.WriteString("(none)\n\n")
	}
	out.WriteString("## Internal Notes\n\n")
	if len(notes) == 0 {
		out.WriteString("(none)\n")
	} else {
		for _, n := range notes {
			if n.Section != nil {
				out.WriteString("**[" + *n.Section + "]** ")
			}
			out.WriteString(n.Body + "\n\n")
		}
	}
	return out.String()
}
