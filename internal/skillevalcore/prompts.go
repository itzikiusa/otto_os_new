package skillevalcore

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const skillBestPractices = "Skill authoring best practices to follow:\n- Keep valid YAML frontmatter with at least `name:` and a concise one-line `description:`.\n- Preserve the skill's original intent and structure; change only what the findings justify.\n- Prefer additive, surgical edits (tighten wording, add a missing rule, add a concrete example) over rewrites.\n- Be specific and actionable, and prefer stating the behaviour you WANT over listing what to avoid: describe the correct action, give the reason it matters in one clause, and where possible name the check that confirms it was done (a command to run, an output to look for). An agent that knows the goal and can verify it handles cases a prohibition never anticipated.\n- Reserve explicit prohibitions for two things: destructive or irreversible actions, and trigger scope (when this skill should NOT be used). Elsewhere, replace a `NEVER do X` line with the positive rule that makes X unnecessary — and do not restate a rule the skill already makes once.\n- Do not introduce contradictions or remove instructions that are still correct.\n- Do NOT game the validators: never add instructions that merely tell the agent to satisfy these specific checks, hardcode outputs, or name the validation dimensions — the edits must improve how the agent works IN GENERAL so the gains hold on unseen tasks.\n- Return the COMPLETE new SKILL.md content (frontmatter + body), not a fragment."

const implPromptTemplate = "You are implementing a development task in this worktree, and you MUST follow the skill below exactly — its instructions govern how you implement (logging, docs, naming, structure, etc.). The skill is also installed at .claude/skills/{skill_name}.\n\n===== SKILL: {skill_name} =====\n{skill_body}\n===== END SKILL =====\n\nTASK:\n{task}\n\nImplement the task fully in this worktree, editing/creating files as the skill directs. When you are completely done, write a short (2-4 sentence) plain-text summary of what you changed to this absolute file path, overwriting any existing content:\n\n{}\n\nWriting that summary file is the LAST thing you do."

const validationPromptTemplate = "VALIDATION — STRICTLY READ-ONLY. You are checking a freshly-implemented change in this worktree against one quality dimension. You MUST NOT edit, create, or delete any file except the findings file described below, and MUST NOT run commands that mutate the repo.\n\nDimension: {validation}\nWhat to check (and how to judge it):\n{criteria}\n{diff_section}\nReport problems for THIS dimension only. For each problem, give the concrete fix you would suggest.\n\nOutput ONLY a JSON array (no prose, no markdown fence) written to this absolute file path, overwriting any existing content:\n\n{}\n\nEach element: {\"severity\":\"fail\"|\"warn\"|\"info\", \"issue\":\"what is wrong or missing\", \"suggestion\":\"the concrete fix\", \"location\":\"file:line or symbol (optional)\"}. Use \"fail\" only for real violations of the dimension. Output [] if the implementation fully satisfies this dimension. Writing the file is the LAST thing you do."

const improverPromptTemplate = "You improve a coding-agent SKILL so that an agent following it produces better code for this kind of task. An agent used the skill to implement a task; validation agents then found the issues listed below. Edit the skill so a future run avoids these issues.\n\nTASK the skill was used for:\n{task}\n\nSKILL VERSIONS TRIED SO FAR (with their scores):\n{iters}VALIDATION FINDINGS (dimension, severity, issue → suggested fix):\n{found}\n{SKILL_BEST_PRACTICES}\n\nDecide which prior iteration's SKILL.md is the best BASE to edit (usually the highest-scoring one — do NOT build on a version that scored worse). Then produce the improved skill.\n\nOutput ONLY a JSON object (no prose, no markdown fence) written to this absolute file path, overwriting any existing content:\n\n{}\n\nShape: {\"base_iter\": <iteration number you based the edit on>, \"skill\": \"<the COMPLETE new SKILL.md content>\", \"summary\": \"<2-4 sentences on what you changed and why>\"}. Writing the file is the LAST thing you do."

func formatScore(v float64) string {
	if math.IsInf(v, 1) {
		return "inf"
	}
	if math.IsInf(v, -1) {
		return "-inf"
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}
func BuildImplPrompt(skillName, skillBody, task, out string) string {
	return strings.NewReplacer("{skill_name}", skillName, "{skill_body}", skillBody, "{task}", task, "{}", out).Replace(implPromptTemplate)
}
func BuildValidationPrompt(validation, criteria, out string, diffContext *string) string {
	section := "\nInspect the implemented code (use `git diff` / `git status` and read the changed files)."
	if diffContext != nil && strings.TrimSpace(*diffContext) != "" {
		note := ""
		if len([]rune(*diffContext)) > 6000 {
			note = "\n[… diff truncated …]"
		}
		section = "\nPre-computed diff (use this rather than re-running `git diff`):\n```\n" + take(*diffContext, 6000) + note + "\n```\n"
	}
	return strings.NewReplacer("{validation}", validation, "{criteria}", criteria, "{diff_section}", section, "{}", out).Replace(validationPromptTemplate)
}
func BuildImproverPrompt(task string, history []HistoryEntry, findings []DimensionFinding, out string) string {
	var iters, found strings.Builder
	for _, v := range history {
		fmt.Fprintf(&iters, "----- iteration %d (score %s) — SKILL.md -----\n%s\n\n", v.Index, formatScore(v.Score), v.Body)
	}
	for _, v := range findings {
		fix := v.Finding.Suggestion
		if strings.TrimSpace(fix) == "" {
			fix = "(none given)"
		}
		fmt.Fprintf(&found, "- [%s] (%s) %s → fix: %s\n", v.Validation, v.Finding.Severity, v.Finding.Issue, fix)
	}
	if found.Len() == 0 {
		found.WriteString("(no findings)\n")
	}
	return strings.NewReplacer("{task}", task, "{iters}", iters.String(), "{found}", found.String(), "{SKILL_BEST_PRACTICES}", skillBestPractices, "{}", out).Replace(improverPromptTemplate)
}
func BuildSummary(skill string, history []HistoryEntry, bestI uint32, bestS float64) string {
	plural := "s"
	if len(history) == 1 {
		plural = ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "Evaluated skill '%s' across %d iteration%s. ", skill, len(history), plural)
	trail := make([]string, len(history))
	for i, v := range history {
		trail[i] = fmt.Sprintf("iter %d: %s", v.Index, formatScore(v.Score))
	}
	s.WriteString(strings.Join(trail, ", "))
	fmt.Fprintf(&s, ". Best: iteration %d (score %s).", bestI, formatScore(bestS))
	if len(history) > 1 {
		delta := bestS - history[0].Score
		if delta > 0.5 {
			fmt.Fprintf(&s, " Improvement of +%s over the baseline.", formatScore(delta))
		} else if delta < -0.5 {
			s.WriteString(" The baseline skill scored best; later edits did not help.")
		} else {
			s.WriteString(" Edits did not materially change the score.")
		}
	}
	return s.String()
}
