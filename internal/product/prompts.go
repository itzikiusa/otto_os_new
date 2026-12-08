package product

import "strings"

func AugmentWithOutPath(base, path string) string {
	return base + "\n\n---\nWhen done, write ONLY your complete result JSON (no prose) to a sibling temporary file beside " + path + ". Then atomically rename that file to " + path + " as your LAST action. Never write partial output to the final path."
}
func BuildAnalysisPrompt(skill, path string, prior *string) string {
	p := skill + "\n\n---\n\nThe full story context is in this file — it may be LARGE, read it fully (in chunks if needed) before answering:\n" + path + "\n\n"
	if prior != nil && *prior != "" {
		p += "## Prior Analysis Summary\n\n" + *prior + "\n\n"
	}
	return p + "---\n\n" + outputContract + "\n"
}

type LensFindings struct{ Name, Provider, FindingsJSON string }

func BuildSummarizerPrompt(skill, title string, lenses []LensFindings) string {
	var p strings.Builder
	if skill != "" {
		p.WriteString(skill + "\n\n---\n\n")
	}
	p.WriteString("## Story: " + title + "\n\n## Lens Findings to Consolidate\n\n")
	for _, l := range lenses {
		p.WriteString("### Lens " + l.Name + " (" + l.Provider + "):\n\n" + l.FindingsJSON + "\n\n")
	}
	p.WriteString("---\n\n" + summarizerContract + "\n")
	return p.String()
}
func BuildRewritePrompt(skill, path string) string {
	return skill + "\n\n---\n\nThe full story context (body, answered questions, analysis summary, learnings) is in this file — it may be LARGE, read it fully (in chunks if needed) before writing:\n" + path + "\n\n---\n\n" + rewriteOutputContract + "\n"
}
func BuildTestsPrompt(skill, path string) string {
	return skill + "\n\n---\n\nThe full story context (body, answered questions, analysis summary, learnings) is in this file — it may be LARGE, read it fully (in chunks if needed) before generating tests:\n" + path + "\n\n---\n\n" + testsOutputContract + "\n"
}
func BuildPlanPrompt(skill, path string) string {
	return skill + "\n\n---\n\nThe full story context (body, answered questions, analysis summary, approved test cases, learnings) is in this file — it may be LARGE, read it fully (in chunks if needed) before planning:\n" + path + "\n\n---\n\n" + planOutputContract + "\n"
}

type PlanCandidate struct{ Provider, PlanMarkdown string }

func BuildPlanSummarizerPrompt(skill, title, path string, candidates []PlanCandidate) string {
	var p strings.Builder
	if skill != "" {
		p.WriteString(skill + "\n\n---\n\n")
	}
	p.WriteString("## Story: " + title + "\n\nThe full story context (body, answered questions, analysis summary, approved test cases, learnings) is in this file — read it fully before consolidating:\n" + path + "\n\n## Candidate Plans to Consolidate\n\n")
	for _, c := range candidates {
		p.WriteString("### Plan (" + c.Provider + "):\n\n" + c.PlanMarkdown + "\n\n")
	}
	p.WriteString("---\n\n" + planSummarizerContract + "\n")
	return p.String()
}
