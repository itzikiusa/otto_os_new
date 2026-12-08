//go:build !otto_usage_report_plugin_only

package reportmodel

import (
	"sort"
	"unicode/utf8"
)

func prefix(s string, n int) string {
	if len(s) >= n && utf8.ValidString(s[:n]) {
		return s[:n]
	}
	return s
}

func MonthlyRollup(rows []DayModelRow) []MonthlyUsage {
	months := map[string]MonthlyUsage{}
	for _, r := range rows {
		key := prefix(r.Day, 7)
		m := months[key]
		m.Month = key
		m.Events += r.Events
		m.InputTokens += r.InputTokens
		m.OutputTokens += r.OutputTokens
		m.CacheReadTokens += r.CacheReadTokens
		m.CacheWriteTokens += r.CacheWriteTokens
		m.TotalTokens += r.TotalTokens
		m.CostUSD += r.CostUSD
		months[key] = m
	}
	out := []MonthlyUsage{}
	for _, m := range months {
		m.CostUSD = Round6(m.CostUSD)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Month < out[j].Month })
	return out
}
