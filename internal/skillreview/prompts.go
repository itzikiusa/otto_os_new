package skillreview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"otto/internal/skillmodel"
	"otto/internal/skills"
	"strings"
)

func reviewerMethod() string {
	if body, ok := skills.BundledBody("skills-reviewer"); ok {
		return body
	}
	return "Review the Agent Skill for spec compliance, trigger precision, workflow quality, examples, references, eval coverage, bloat, conflicts, and risky scripts. Score each 0-5 and give a verdict of Ready / Ready with fixes / Do not publish."
}
func instructionsBlock(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return "\n\nAdditional instructions from the user — honor these on top of the review method (they may add context such as recent commits fixing a previous review round, or known issues from earlier implementations):\n" + s + "\n"
}
func agentPrompt(name, dir, method, instructions, out string) string {
	return fmt.Sprintf("You are auditing the Agent Skill package `%s` located at:\n%s\n\nRead its SKILL.md and every file under references/, examples/, scripts/, evals/. Local machine files (e.g. `.mcp.json`, `.DS_Store`, `.git/`, `.env*`) are NOT part of the package — ignore them and do not report on them. Apply the following review method:\n\n---\n%s\n---%s\nWhen finished, write your findings as a JSON array to this absolute path, overwriting any existing content:\n\n%s\n\nEach element MUST be an object with these string fields: `severity` (Critical|High|Medium|Low), `code` (a short SCREAMING_SNAKE code), `title`, `evidence` (file/quote), `why`, `fix`. Write ONLY the JSON array to that file (no prose, no markdown fence). Writing the file is the last thing you do.", name, dir, method, instructionsBlock(instructions), out)
}
func summarizerPrompt(name string, report skillmodel.SkillStaticReport, batches []string, instructions string) string {
	raw, _ := skillmodel.Marshal(report)
	return fmt.Sprintf("Aggregate these skill-review findings for `%s` into ONE deduped, severity-ranked report.\n\nStatic analysis:\n%s\n\nReviewer agent findings (JSON arrays):\n%s%s\nRespond with ONLY a JSON object (no prose, no fence) with fields: `verdict` (Ready|Ready with fixes|Do not publish), `average_score` (0-5 number), `scorecard` (array of {area,score,notes}), `findings` (array of {severity,code,title,evidence,why,fix} — deduped, most severe first), `patch_plan` (array of short, highest-leverage-first fix strings).", name, raw, strings.Join(batches, "\n"), instructionsBlock(instructions))
}
func fixerPrompt(review skillmodel.SkillReview, findings []skillmodel.SkillFinding, plan []string, instructions, dir, out string) string {
	raw, _ := skillmodel.Marshal(findings)
	var pretty bytes.Buffer
	_ = json.Indent(&pretty, raw, "", "  ")
	p := ""
	if len(plan) > 0 {
		var steps strings.Builder
		for i, s := range plan {
			fmt.Fprintf(&steps, "%d. %s\n", i+1, s)
		}
		p = "\nPatch plan (highest leverage first):\n" + steps.String()
	}
	verdict := ""
	if review.Summary != nil {
		verdict = review.Summary.Verdict
	} else if review.StaticReport != nil {
		verdict = review.StaticReport.Verdict
	}
	return fmt.Sprintf("A multi-agent review of the Agent Skill package `%s` (verdict: %s) produced the findings below. Apply the fixes directly to the package, which lives at:\n%s\n\nWork through the patch plan and findings most-severe first. Edit files in place; add missing files (examples/, evals/evals.json, README…) where a finding calls for them. Skip a finding if it is wrong or does not apply — note why instead of forcing a change. Do NOT touch local machine files (`.mcp.json`, `.DS_Store`, `.git/`, `.env*`).%s\nFindings (JSON):\n%s%s%s\nWhen finished, write ONLY a JSON object (no prose, no fence) summarizing what you did to this absolute path, overwriting any existing content:\n\n%s\n\n{\"applied\": [\"…\"], \"skipped\": [\"…\"], \"notes\": \"…\"} — writing the file is the last thing you do.", review.SkillName, verdict, dir, p, pretty.String(), instructionsBlock(review.Instructions), instructionsBlock(instructions), out)
}
