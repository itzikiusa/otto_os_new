package insights

import (
	"context"
	"otto/internal/insightsarchive"
)

type SavedReportReader = insightsarchive.SavedReportReader

func readSavedReport(ctx context.Context, dir, key string, worker SavedReportReader) (ReportStatus, bool) {
	return insightsarchive.ReadSavedReport(ctx, dir, key, worker)
}
