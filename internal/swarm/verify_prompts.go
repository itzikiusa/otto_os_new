package swarm

import (
	"encoding/json"
	"fmt"
	"otto/internal/swarmrepo"
	"strconv"
	"strings"
)

func VerifyPrompt(goal swarmrepo.SwarmGoal, base string, scrutiny uint32) string {
	var s strings.Builder
	s.WriteString("You are the LEADER verifying ONE goal of a teammate's completed work, in their git worktree (your CWD).\n\n")
	fmt.Fprintf(&s, "## Goal\n**%s**\n%s\n\n", goal.Title, goal.Description)
	if goal.Metric != nil {
		fmt.Fprintf(&s, "Metric: `%s`", *goal.Metric)
		if goal.TargetValue != nil {
			comparator := "lte"
			if goal.Comparator != nil {
				comparator = *goal.Comparator
			}
			fmt.Fprintf(&s, " — target %s %s", comparator, strconv.FormatFloat(*goal.TargetValue, 'f', -1, 64))
		}
		if goal.BlockValue != nil {
			fmt.Fprintf(&s, " (block threshold: %s)", strconv.FormatFloat(*goal.BlockValue, 'f', -1, 64))
		}
		s.WriteByte('\n')
	}
	if goal.VerifyCmd != nil {
		fmt.Fprintf(&s, "Ground-truth by RUNNING this command in the CWD and reading its output/timing:\n```\n%s\n```\n", *goal.VerifyCmd)
	}
	fmt.Fprintf(&s, "\n## How to inspect\nReview the diff of this work: `git diff %s...HEAD` and read the changed files.\n", base)
	if scrutiny > 1 {
		fmt.Fprintf(&s, "\n⚠️ A PRIOR pass on THIS goal FAILED (this is attempt #%d). Re-examine the WHOLE goal from scratch — re-run the verify command, re-read the full diff, and look for ANYTHING the earlier pass missed, not only the previously-reported items.\n", scrutiny)
	}
	s.WriteString("\n## What matters\nJudge the goal's PRIMARY objective. Focus on IMPORTANT problems — correctness, the metric/target, real duplication, broken standards. Petty/stylistic nits (a variable you'd name differently) are NEVER blockers: if the only issues are nits, set `target_met:true` and list them as notes. For a metric goal: if measured is within the target → `target_met:true`; close-but-over (between target and the block threshold) → `target_met:false, blocker:false` (a warning to push toward); far over (past the block threshold) → `target_met:false, blocker:true`. Example: target \"under 2 min\" — a 2.5 min result is a warning, 7 min is a blocker. You decide.\n")
	s.WriteString("\n## Output\nReply with EXACTLY ONE ```json block and nothing else:\n```json\n{\"target_met\": true|false, \"blocker\": true|false, \"severity\": \"none|minor|major|blocker\", \"measured\": \"<value or null>\", \"summary\": \"one line\", \"findings\": [{\"severity\":\"...\",\"title\":\"...\",\"detail\":\"...\",\"file\":\"path:line\",\"fix\":\"what to change\"}]}\n```\n")
	return s.String()
}
func findingString(raw json.RawMessage, key string) string {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return value
}
func FixPrompt(goal swarmrepo.SwarmGoal, v Verdict) string {
	var s strings.Builder
	s.WriteString("Your work did NOT yet meet a goal. Fix it in THIS worktree (your CWD), commit your changes, then report done.\n\n")
	fmt.Fprintf(&s, "## Goal not met\n**%s**\n%s\n\n", goal.Title, goal.Description)
	if v.Summary != "" {
		fmt.Fprintf(&s, "Leader's summary: %s\n\n", v.Summary)
	}
	if len(v.Findings) > 0 {
		s.WriteString("## Issues to fix (all of them)\n")
		for i, f := range v.Findings {
			file := findingString(f, "file")
			if file != "" {
				file = "(" + file + ")"
			}
			fmt.Fprintf(&s, "%d. %s — %s %s\n   fix: %s\n", i+1, findingString(f, "title"), findingString(f, "detail"), file, findingString(f, "fix"))
		}
		s.WriteByte('\n')
	}
	s.WriteString("Make the real change (don't just claim it). Reuse existing flows, avoid duplication, follow the project's standards. When finished, COMMIT in this worktree and reply with EXACTLY ONE ```json block:\n```json\n{\"done\": true, \"summary\": \"what you changed\"}\n```\n")
	return s.String()
}
