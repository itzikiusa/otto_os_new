//go:build !otto_usage_report_plugin_only

package reportmodel

import (
	"math"
	"testing"
)

func dayModel(day, model string, tokens uint64, cost float64) DayModelRow {
	return DayModelRow{Day: day, Provider: "claude", Model: model, Events: 1, InputTokens: tokens, TotalTokens: tokens, CostUSD: cost}
}
func TestSourceMonthlyGroupsAndRoundsOnce(t *testing.T) {
	m := MonthlyRollup([]DayModelRow{dayModel("2026-09-30", "a", 5, .1000004), dayModel("2026-10-01", "a", 7, .2), dayModel("2026-10-01", "b", 3, .3), dayModel("2026-09-02", "b", 1, .0000004)})
	if len(m) != 2 || m[0].Month != "2026-09" || m[0].TotalTokens != 6 || m[0].Events != 2 || m[1].Month != "2026-10" || m[1].TotalTokens != 10 || m[1].Events != 2 || m[0].CostUSD != .100001 || m[1].CostUSD != .5 {
		t.Fatal(m)
	}
}

func TestMonthlySourcePreservesUnicodeMonthOverflowAndNegativeZero(t *testing.T) {
	months := MonthlyRollup([]DayModelRow{{Day: "123456💡", Events: math.MaxUint64, CostUSD: -.0000004}, {Day: "123456💡", Events: 1}})
	if len(months) != 1 || months[0].Month != "123456💡" || months[0].Events != 0 || !math.Signbit(months[0].CostUSD) {
		t.Fatal(months)
	}
}
