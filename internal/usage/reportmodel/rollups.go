package reportmodel

import (
	"math"
	"sort"
)

const ReportSessionLimit uint32 = 1000

type ReportOptions struct {
	SessionsLimit uint32
	DailyModels   bool
}

func DefaultReportOptions() ReportOptions { return ReportOptions{ReportSessionLimit, true} }
func Round6(x float64) float64            { return math.Round(x*1e6) / 1e6 }
func TopSessions(totals []SessionTotals, limit uint) []SessionUsage {
	rows := append([]SessionTotals(nil), totals...)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].TotalTokens == rows[j].TotalTokens {
			return rows[i].Events > rows[j].Events
		}
		return rows[i].TotalTokens > rows[j].TotalTokens
	})
	if limit < uint(len(rows)) {
		rows = rows[:int(limit)]
	}
	out := []SessionUsage{}
	for _, r := range rows {
		out = append(out, SessionUsage{SessionID: r.SessionID, WorkspaceID: r.WorkspaceID, Provider: r.Provider, Model: r.Model, Events: r.Events, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens, CacheWriteTokens: r.CacheWriteTokens, TotalTokens: r.TotalTokens, CostUSD: r.CostUSD, LastActive: r.LastActive})
	}
	return out
}
func SummaryRollups(rows []DayModelRow) ([]ProviderUsage, []DailyUsage, []ModelUsage, []DailyModelUsage) {
	providers := map[string]ProviderUsage{}
	days := map[string]DailyUsage{}
	type modelKey struct{ provider, model string }
	models := map[modelKey]ModelUsage{}
	dailyModels := []DailyModelUsage{}
	for _, r := range rows {
		p := providers[r.Provider]
		p.Provider = r.Provider
		p.Events += r.Events
		p.InputTokens += r.InputTokens
		p.OutputTokens += r.OutputTokens
		p.CacheReadTokens += r.CacheReadTokens
		p.CacheWriteTokens += r.CacheWriteTokens
		p.TotalTokens += r.TotalTokens
		p.CostUSD += r.CostUSD
		providers[r.Provider] = p
		d := days[r.Day]
		d.Day = r.Day
		d.Events += r.Events
		d.InputTokens += r.InputTokens
		d.OutputTokens += r.OutputTokens
		d.CacheReadTokens += r.CacheReadTokens
		d.CacheWriteTokens += r.CacheWriteTokens
		d.TotalTokens += r.TotalTokens
		d.CostUSD += r.CostUSD
		days[r.Day] = d
		key := modelKey{r.Provider, r.Model}
		m := models[key]
		m.Provider = r.Provider
		m.Model = r.Model
		m.Events += r.Events
		m.InputTokens += r.InputTokens
		m.OutputTokens += r.OutputTokens
		m.CacheReadTokens += r.CacheReadTokens
		m.CacheWriteTokens += r.CacheWriteTokens
		m.TotalTokens += r.TotalTokens
		m.CostUSD += r.CostUSD
		models[key] = m
		dailyModels = append(dailyModels, DailyModelUsage{Day: r.Day, Provider: r.Provider, Model: r.Model, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens, CacheWriteTokens: r.CacheWriteTokens, TotalTokens: r.TotalTokens, CostUSD: Round6(r.CostUSD)})
	}
	pout, dout, mout := []ProviderUsage{}, []DailyUsage{}, []ModelUsage{}
	for _, p := range providers {
		p.CostUSD = Round6(p.CostUSD)
		pout = append(pout, p)
	}
	for _, d := range days {
		d.CostUSD = Round6(d.CostUSD)
		dout = append(dout, d)
	}
	for _, m := range models {
		m.CostUSD = Round6(m.CostUSD)
		mout = append(mout, m)
	}
	// Source BTreeMap iteration precedes stable token/events sorting; the final
	// lexical keys make that tie order explicit rather than Go-map dependent.
	sort.Slice(pout, func(i, j int) bool {
		a, b := pout[i], pout[j]
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		if a.Events != b.Events {
			return a.Events > b.Events
		}
		return a.Provider < b.Provider
	})
	sort.Slice(dout, func(i, j int) bool { return dout[i].Day < dout[j].Day })
	sort.Slice(mout, func(i, j int) bool {
		a, b := mout[i], mout[j]
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		if a.Events != b.Events {
			return a.Events > b.Events
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		return a.Model < b.Model
	})
	return pout, dout, mout, dailyModels
}
