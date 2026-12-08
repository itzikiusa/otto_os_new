package runwithotto

import (
	"context"
	"fmt"
	"os"
	"otto/internal/orderedjson"
	"strings"
	"unicode/utf8"
)

func sourceMeta(entries ...any) *orderedjson.Object {
	o := orderedjson.New()
	for i := 0; i+1 < len(entries); i += 2 {
		o.Set(entries[i].(string), entries[i+1])
	}
	return o
}
func resolveChannel(run Run) ResolvedSource {
	seed := run.Goal
	if run.ContextSummary != nil && *run.ContextSummary != "" {
		seed = *run.ContextSummary
	}
	return ResolvedSource{Title: run.Title, BodyMD: cleanSource(seed), Goal: run.Goal, Metadata: sourceMeta("origin", string(run.OriginKind))}
}
func (s *Sources) resolveStory(ctx context.Context, run Run) (ResolvedSource, error) {
	story, err := s.product.GetStory(ctx, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	if err = sameWorkspace(run.WorkspaceID, story.WorkspaceID, "product story"); err != nil {
		return ResolvedSource{}, err
	}
	return ResolvedSource{Title: story.Title, BodyMD: cleanSource(fmt.Sprintf("Source: %s (%s)\nStage: %s\nTags: %s", story.SourceKey, story.URL, story.Stage, story.Tags)), Goal: "Implement the product story: " + story.Title, SourceURL: &story.URL, RepoHint: story.CWD, Metadata: sourceMeta("story_id", story.ID, "source_key", story.SourceKey)}, nil
}
func (s *Sources) resolveFinding(ctx context.Context, run Run) (ResolvedSource, error) {
	f, err := s.findings.GetFull(ctx, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	if err = sameWorkspace(run.WorkspaceID, f.WorkspaceID, "finding"); err != nil {
		return ResolvedSource{}, err
	}
	body := fmt.Sprintf("Severity: %s\n\n%s\n\n## Evidence\n%s", f.Severity, f.Body, f.Evidence)
	if f.SuggestedFix != nil {
		body += "\n\n## Suggested fix\n" + *f.SuggestedFix
	}
	if f.Path != nil {
		body += "\n\nLocation: " + *f.Path
	}
	return ResolvedSource{Title: f.Title, BodyMD: cleanSource(body), Goal: "Fix the review finding: " + f.Title, Metadata: sourceMeta("finding_id", f.ID, "severity", string(f.Severity))}, nil
}
func asciiLower(value string) string {
	out := []byte(value)
	for i, b := range out {
		if b >= 'A' && b <= 'Z' {
			out[i] = b + 32
		}
	}
	return string(out)
}
func (s *Sources) resolveTest(ctx context.Context, run Run) (ResolvedSource, error) {
	testRun, err := s.product.GetTestcaseRun(ctx, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	story, err := s.product.GetStory(ctx, testRun.StoryID)
	if err != nil {
		return ResolvedSource{}, err
	}
	if err = sameWorkspace(run.WorkspaceID, story.WorkspaceID, "test case run"); err != nil {
		return ResolvedSource{}, err
	}
	cases, err := s.product.ListTestcases(ctx, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	listed := cases[:0:0]
	for _, c := range cases {
		switch asciiLower(c.Status) {
		case "failed", "failing", "rejected":
			listed = append(listed, c)
		}
	}
	failing := len(listed)
	if failing == 0 {
		listed = cases
	}
	lines := []string{}
	for i, c := range listed {
		if i == 20 {
			break
		}
		lines = append(lines, fmt.Sprintf("- [%s] %s (%s)", c.Status, c.Title, c.Category))
	}
	return ResolvedSource{Title: fmt.Sprintf("Failing test cases (%d)", failing), BodyMD: cleanSource(strings.Join(lines, "\n")), Goal: "Make the failing test case(s) pass.", SourceURL: testRun.ConfluenceURL, Metadata: sourceMeta("run_id", testRun.ID, "failing", failing)}, nil
}
func (s *Sources) resolveReport(ctx context.Context, run Run) (ResolvedSource, error) {
	report, err := s.scheduled.GetRun(ctx, run.SourceRef)
	if err != nil {
		return ResolvedSource{}, err
	}
	if err = sameWorkspace(run.WorkspaceID, report.WorkspaceID, "scheduled-task run"); err != nil {
		return ResolvedSource{}, err
	}
	body := report.Summary
	if report.ReportPath != nil {
		raw, err := os.ReadFile(*report.ReportPath)
		if err == nil && utf8.Valid(raw) {
			body = string(raw)
		}
	}
	return ResolvedSource{Title: "Scheduled report (" + report.Status + ")", BodyMD: cleanSource(body), Goal: "Act on the findings in this scheduled-task report.", Metadata: sourceMeta("run_id", report.ID, "task_id", report.TaskID)}, nil
}
