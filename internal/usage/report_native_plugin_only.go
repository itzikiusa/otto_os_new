//go:build otto_usage_report_plugin_only

package usage

import "otto/internal/usage/reportmodel"

func completeNativeAdvancedReport(out UsageReport, grouped []reportmodel.DayModelRow, _ bool) (UsageReport, error) {
	if len(grouped) == 0 && len(out.Sessions) == 0 {
		return out, nil
	}
	return UsageReport{}, ErrAdvancedReportUnavailable
}
