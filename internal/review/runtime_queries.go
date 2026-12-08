package review

import (
	"context"
	"fmt"
	"otto/internal/findingsrepo"
	"otto/internal/meta"
	"sort"
)

func findingOpen(row findingsrepo.ReviewFindingRow) bool {
	return row.State == findingsrepo.StateOpen || row.State == findingsrepo.StateRegressed
}
func (r *Runtime) ReviewFindingsCounts(ctx context.Context, id string) (total, open, blocker uint64) {
	rows, _ := r.o.Findings.ListForReview(ctx, id)
	total = uint64(len(rows))
	for _, row := range rows {
		if findingOpen(row) {
			open++
			if IsBlockingSeverity(row.Severity) {
				blocker++
			}
		}
	}
	return
}
func (r *Runtime) ReviewOpenCountsBySeverity(ctx context.Context, id string) (bug, warn, info uint64) {
	rows, _ := r.o.Findings.ListForReview(ctx, id)
	for _, row := range rows {
		if !findingOpen(row) {
			continue
		}
		switch asciiLower(row.Severity) {
		case "bug", "blocker", "critical", "high":
			bug++
		case "warn", "warning", "major", "medium", "minor":
			warn++
		case "info", "nit", "note", "low":
			info++
		default:
			warn++
		}
	}
	return
}
func (r *Runtime) ReviewFindingBriefs(ctx context.Context, id string, max uint64) []string {
	rows, _ := r.o.Findings.ListForReview(ctx, id)
	open := make([]findingsrepo.ReviewFindingRow, 0, len(rows))
	for _, row := range rows {
		if findingOpen(row) {
			open = append(open, row)
		}
	}
	sort.SliceStable(open, func(i, j int) bool { return SeverityRank(open[i].Severity) < SeverityRank(open[j].Severity) })
	out := []string{}
	for i, row := range open {
		if uint64(i) >= max {
			break
		}
		severity := "🔵"
		rank := SeverityRank(row.Severity)
		if rank < 2 {
			severity = "🔴"
		} else if rank == 2 {
			severity = "🟡"
		}
		body := ""
		for _, line := range sourceLines(row.Body) {
			if trim(line) != "" {
				body = trim(line)
				break
			}
		}
		if len([]rune(body)) > 140 {
			body = clipChars(body, 140) + "…"
		}
		brief := severity + " " + body
		if row.Path != nil && *row.Path != "" {
			loc := ""
			if row.Line != nil {
				loc = fmt.Sprintf(":%d", *row.Line)
			}
			brief += " (`" + *row.Path + loc + "`)"
		}
		out = append(out, brief)
	}
	return out
}
func (r *Runtime) DefaultReviewProvider(ctx context.Context) string {
	candidate, e := r.o.Resolver.GlobalDefaultProvider(ctx)
	if e != nil {
		candidate = ""
	}
	return meta.ResolveProvider([]string{candidate})
}
func (r *Runtime) EffectiveReviewMode(ctx context.Context, repoID *string) (Mode, string) {
	if repoID != nil {
		return ModeSource(r.LoadConfigForRepo(ctx, *repoID))
	}
	return ModeSource(r.LoadConfig(ctx))
}
func (r *Runtime) ReviewWaitBudgetSeconds(ctx context.Context, repoID string, diffLen int) (uint64, error) {
	return ReviewWaitBudgetSeconds(r.LoadConfigForRepo(ctx, repoID), diffLen)
}

// A source score's unknown vocabulary deliberately remains the middle tier;
// it differs from the UI's severity-dot ranking and is not silently normalized.
