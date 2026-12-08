package proof

import (
	"context"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"strings"
)

// RunPRCheckFrom records a real consistency report. A missing cwd is source-valid;
// a supplied concrete Git reader uses its actual summary, with source best-effort errors.
func (s *Service) RunPRCheckFrom(ctx context.Context, pack Pack, title, description string, base *string, git GitRepoReader, by string) (PRConsistencyReport, error) {
	input := PRConsistencyInput{Title: redact.RedactText(title).Value, Description: redact.RedactText(description).Value, FilesChanged: []string{}}
	if !nilGitRepoReader(git) {
		files, err := git.DiffSummary(ctx, base)
		if err == nil {
			for _, f := range files {
				input.FilesChanged = append(input.FilesChanged, f.Path)
				if f.Added != nil {
					input.Additions += *f.Added
				}
				if f.Deleted != nil {
					input.Deletions += *f.Deleted
				}
			}
		}
	}
	arts, err := s.repo.ListArtifactsMeta(ctx, pack.ID)
	if err != nil {
		return PRConsistencyReport{}, err
	}
	for _, a := range arts {
		input.HasPassingTests = input.HasPassingTests || IsCurrentPassingTest(a, arts)
		input.HasFailingTests = input.HasFailingTests || (IsTestArtifact(a) && a.Status == ArtifactFailed)
	}
	report := CheckPRConsistency(input)
	label := "weak — review the description"
	if report.HardFail {
		label = "FAILED — inconsistent with the change"
	} else if report.Passed {
		label = "passed"
	}
	var body strings.Builder
	fmt.Fprintf(&body, "PR consistency: %d/100 (%s)\n", report.Score, label)
	for _, check := range report.Checks {
		mark := " "
		if check.Passed {
			mark = "x"
		}
		fmt.Fprintf(&body, "[%s] %s — %s\n", mark, check.Label, check.Detail)
	}
	metadata := orderedjson.New()
	metadata.Set("evidence", "pr_check")
	metadata.Set("score", report.Score)
	metadata.Set("hard_fail", report.HardFail)
	metadata.Set("report", report)
	if _, err = s.UpsertContentArtifact(ctx, pack, ArtifactPRCheck, "PR consistency", body.String(), PRCheckArtifactStatus(report), metadata, by); err != nil {
		return report, err
	}
	_, err = s.RecomputeAndEmit(ctx, pack.ID)
	return report, err
}
