package automation

import (
	"fmt"
	"strings"
)

func goalContext(loop GoalLoop) string {
	d := loop.Definition
	var s strings.Builder
	s.WriteString("# GOAL: " + d.Title + "\n")
	if d.Summary != "" {
		s.WriteString(d.Summary + "\n")
	}
	if len(d.Objectives) > 0 {
		s.WriteString("\n## Objectives\n")
		for _, v := range d.Objectives {
			s.WriteString("- " + v + "\n")
		}
	}
	s.WriteString("\n## Acceptance criteria (the loop stops only when ALL are met)\n")
	for _, c := range d.AcceptanceCriteria {
		fmt.Fprintf(&s, "- [%s] %s — verify: %s\n", c.ID, c.Text, c.Verify)
	}
	if len(d.Constraints) > 0 {
		s.WriteString("\n## Constraints\n")
		for _, v := range d.Constraints {
			s.WriteString("- " + v + "\n")
		}
	}
	if len(d.OutOfScope) > 0 {
		s.WriteString("\n## Out of scope\n")
		for _, v := range d.OutOfScope {
			s.WriteString("- " + v + "\n")
		}
	}
	if len(loop.Config.SourceLinks) > 0 {
		s.WriteString("\n## Approved sources\n" + strings.Join(loop.Config.SourceLinks, "\n") + "\n")
	}
	if len(loop.Config.Skills) > 0 {
		s.WriteString("\n## Selected skills\nUse the relevant skills; report missing skills as blockers.\n" + strings.Join(loop.Config.Skills, "\n") + "\n")
	}
	ledger, e := sourceJSON(loop.Ledger)
	if e != nil {
		ledger = nil
	}
	s.WriteString("\n## Persisted decisions and next action\n")
	s.Write(ledger)
	s.WriteByte('\n')
	return s.String()
}

func goalPlannerPrompt(loop GoalLoop, contextIn string, prior *GoalLoopEvaluation, iteration uint32) string {
	s := loop.Config.Planner.Prompt + "\n\n" + goalContext(loop) + "\n\n"
	s += fmt.Sprintf("This is iteration %d of at most %d.\n", iteration, loop.Limits.MaxIterations)
	if contextIn != "" {
		s += "\n## Context so far (auxiliary memory)\n" + contextIn + "\n"
	}
	if prior != nil {
		unmet := []string{}
		for _, c := range prior.Criteria {
			if !c.Met {
				unmet = append(unmet, c.ID)
			}
		}
		s += fmt.Sprintf("\n## Previous evaluation\nprogress: %d%% · verdict: %s\nunmet criteria: %s\nfeedback: %s\n", prior.ProgressPct, prior.Verdict, strings.Join(unmet, ", "), prior.Feedback)
	}
	s += "\nProduce a concrete, minimal plan for THIS iteration to close the unmet criteria. Reply with the plan as plain text."
	return s
}
func goalExecutorPrompt(loop GoalLoop, executor GoalLoopAgentCfg, plan, contextIn, outPath string) string {
	s := fmt.Sprintf("You are \"%s\", an executor on an autonomous goal loop working in this isolated directory.\n\n%s\n\n", executor.Name, goalContext(loop))
	if loop.Config.AllowCommits {
		s += "## Execution policy\nLocal commits are allowed. Never push, publish, open a PR or send messages without a separately authorized user action.\n\n"
	} else {
		s += "## Execution policy\nDo not stage or commit changes. Leave tracked and untracked work in this directory for review. Never push, publish, open a PR or send messages.\n\n"
	}
	if loop.Config.Mode == "research" {
		s += "This is a research goal. Produce a findings.md report with cited evidence; do not change repository code or create git history.\n"
	}
	if strings.TrimSpace(executor.PromptExtra) != "" {
		s += "## Your focus\n" + executor.PromptExtra + "\n\n"
	}
	if contextIn != "" {
		s += "## Context so far\n" + contextIn + "\n\n"
	}
	s += "## This iteration's plan\n" + plan + "\n\n"
	s += "---\nDo the work toward the acceptance criteria, following the execution policy above. Finally, write a JSON object describing what you did to this absolute file path, overwriting any existing content:\n\n" + outPath + "\n\nSchema: {\"summary\": string, \"changed_files\": [string], \"notes\": string, \"blockers\": [string]}.\nWrite ONLY the JSON object to that file (no prose, no markdown fence). Writing the file is the LAST thing you do."
	return s
}
func goalDigesterPrompt(contextIn, plan string, summaries []string, evaluation GoalLoopEvaluation) string {
	return fmt.Sprintf("Compress the running context plus this iteration into a concise summary (a few hundred words max): what is done, current state, what remains, key decisions, blockers. The git worktree is the source of truth; this is auxiliary memory.\n\n## Prior context\n%s\n\n## This iteration plan\n%s\n\n## Executor results\n%s\n\n## Evaluation\nprogress %d%% · verdict %s · feedback: %s\n\nReply with ONLY the updated summary text.", contextIn, plan, strings.Join(summaries, "\n"), evaluation.ProgressPct, evaluation.Verdict, evaluation.Feedback)
}
func goalEvaluatorPrompt(loop GoalLoop, summaries []string) string {
	return loop.Config.Evaluator.Prompt + "\n\n" + goalContext(loop) + "\n\n## Executor results this iteration\n" + strings.Join(summaries, "\n") + "\n\nReply with ONLY a JSON object: {\"progress_pct\": 0-100, \"verdict\": \"achieved|continue|blocked\", \"criteria\": [{\"id\": string, \"met\": bool, \"evidence\": string}], \"feedback\": string, \"rationale\": string}. Include one entry per acceptance criterion. Provide concrete evidence for every met=true."
}
