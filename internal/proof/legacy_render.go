package proof

import (
	"fmt"
	"otto/internal/findingmodel"
	"strings"
)

func RenderLegacyMarkdown(pack findingmodel.ReviewProofPack) string {
	var md strings.Builder
	s := pack.Summary
	fmt.Fprintf(&md, "# Proof Pack — review %s\n\n_Generated %s_\n\n## Summary\n\n", pack.ReviewID, pack.GeneratedAt)
	fmt.Fprintf(&md, "- Findings: **%d** (verified %d, fixed %d, open %d)\n- With fixing commit: %d · With regression test: %d\n\n", s.Total, s.Verified, s.Fixed, s.Open, s.WithCommit, s.WithTest)
	md.WriteString("## Findings\n\n")
	for _, entry := range pack.Findings {
		f := entry.Finding
		fmt.Fprintf(&md, "### [%s] %s — %s\n\n", f.Severity, f.Title, f.Status)
		if f.Path != nil {
			location := *f.Path
			if f.Line != nil {
				location = fmt.Sprintf("%s:%d", *f.Path, *f.Line)
				if f.LineEnd != nil && *f.LineEnd != *f.Line {
					location = fmt.Sprintf("%s:%d-%d", *f.Path, *f.Line, *f.LineEnd)
				}
			}
			fmt.Fprintf(&md, "- Location: `%s`\n", location)
		}
		if f.LinkedCommit != nil && *f.LinkedCommit != "" {
			fmt.Fprintf(&md, "- Fixed by commit: `%s`\n", *f.LinkedCommit)
		}
		if f.LinkedTest != nil && *f.LinkedTest != "" {
			fmt.Fprintf(&md, "- Guarded by test: `%s`\n", *f.LinkedTest)
		}
		if f.JiraKey != nil {
			fmt.Fprintf(&md, "- Jira: %s\n", *f.JiraKey)
		}
		if text := strings.TrimSpace(f.Evidence); text != "" {
			fmt.Fprintf(&md, "\n**Evidence**\n\n```\n%s\n```\n", text)
		}
		if text := strings.TrimSpace(f.AgentReasoningSummary); text != "" {
			fmt.Fprintf(&md, "\n**Reasoning:** %s\n", text)
		}
		if f.SuggestedFix != nil && strings.TrimSpace(*f.SuggestedFix) != "" {
			fmt.Fprintf(&md, "\n**Suggested fix:** %s\n", strings.TrimSpace(*f.SuggestedFix))
		}
		if len(entry.Events) > 0 {
			md.WriteString("\n**Timeline**\n\n")
			for _, event := range entry.Events {
				fmt.Fprintf(&md, "- `%s` %s by %s\n", event.CreatedAt, event.Kind, event.Actor)
			}
		}
		md.WriteByte('\n')
	}
	if len(pack.RepoRules) > 0 {
		md.WriteString("## Repo rules generated\n\n")
		for _, rule := range pack.RepoRules {
			fmt.Fprintf(&md, "- **%s** — %s\n", rule.Title, strings.TrimSpace(rule.Body))
		}
	}
	return md.String()
}
