package usage

import (
	"context"
	"errors"
	"math"

	"otto/internal/usage/reportmodel"
)

// ErrAdvancedReportUnavailable indicates that an edition excluded the native
// Advanced report calculator and the verified worker could not serve the report.
var ErrAdvancedReportUnavailable = errors.New("Advanced Usage report is unavailable in this edition")

type ReportProjection struct {
	Totals      reportmodel.TokenTotals    `json:"totals"`
	Daily       []DailyUsage               `json:"daily"`
	Monthly     []reportmodel.MonthlyUsage `json:"monthly"`
	Models      []ModelUsage               `json:"models"`
	DailyModels []DailyModelUsage          `json:"daily_models"`
}

type ReportRollupFunc func(context.Context, []reportmodel.DayModelRow, bool) (ReportProjection, bool)

// The installed reducer omits zero-token, nonpositive-cost rows and models.
// Keep the native projection for those rows, signed adjustments and token
// overflow. Bound the optional exchange independently of the HTTP report cap.
func UsageReportWorkerEligible(groups []reportmodel.DayModelRow) bool {
	if len(groups) == 0 || len(groups) > 4096 {
		return false
	}
	var total uint64
	for _, row := range groups {
		if len(row.Day) != 10 || len(row.Provider) > 256 || len(row.Model) > 256 ||
			row.Day[4] != '-' || row.Day[7] != '-' {
			return false
		}
		for i := range len(row.Day) {
			if i != 4 && i != 7 && (row.Day[i] < '0' || row.Day[i] > '9') {
				return false
			}
		}
		if math.Signbit(row.CostUSD) || math.IsNaN(row.CostUSD) || math.IsInf(row.CostUSD, 0) ||
			(row.TotalTokens == 0 && row.CostUSD == 0) || math.MaxUint64-total < row.TotalTokens {
			return false
		}
		total += row.TotalTokens
	}
	return true
}
