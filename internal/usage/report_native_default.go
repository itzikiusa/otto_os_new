//go:build !otto_usage_report_plugin_only

package usage

import "otto/internal/usage/reportmodel"

func completeNativeAdvancedReport(out UsageReport, grouped []reportmodel.DayModelRow, dailyModels bool) (UsageReport, error) {
	out.Monthly = reportmodel.MonthlyRollup(grouped)
	var groupedDaily []DailyModelUsage
	_, out.Daily, out.Models, groupedDaily = reportmodel.SummaryRollups(grouped)
	if dailyModels {
		out.DailyModels = groupedDaily
	}
	for _, d := range out.Daily {
		out.Totals.Add(reportmodel.TokenTotals{InputTokens: d.InputTokens, OutputTokens: d.OutputTokens, CacheReadTokens: d.CacheReadTokens, CacheWriteTokens: d.CacheWriteTokens, TotalTokens: d.TotalTokens, CostUSD: d.CostUSD})
	}
	out.Totals.CostUSD = reportmodel.Round6(out.Totals.CostUSD)
	return out, nil
}
