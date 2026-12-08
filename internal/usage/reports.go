package usage

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"otto/internal/chronotime"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
)

type UsageScope = reportmodel.UsageScope
type ReportOptions = reportmodel.ReportOptions
type UsageSummary = reportmodel.UsageSummary
type UsageReport = reportmodel.UsageReport
type SessionTotals = reportmodel.SessionTotals
type SessionUsage = reportmodel.SessionUsage
type FeatureUsage = reportmodel.FeatureUsage
type ProviderUsage = reportmodel.ProviderUsage
type DailyUsage = reportmodel.DailyUsage
type DailyModelUsage = reportmodel.DailyModelUsage
type ModelUsage = reportmodel.ModelUsage
type TailerStatus = reportmodel.TailerStatus
type TailerState = reportmodel.TailerState

type totalsKey struct {
	days uint32
	otto bool
}
type totalsMemo struct {
	key        totalsKey
	generation uint64
	at         time.Time
	rows       []SessionTotals
}
type lastTotals struct {
	saved      time.Time
	day        string
	generation uint64
	rows       []SessionTotals
}
type reportsState struct {
	mu       sync.Mutex
	memo     *totalsMemo
	last     map[totalsKey]lastTotals
	statusMu sync.Mutex
	status   *TailerStatus
}

func (e *Engine) SetTailerStatus(status TailerStatus) {
	e.reports.statusMu.Lock()
	defer e.reports.statusMu.Unlock()
	copy := status
	if status.Cause != nil {
		s := *status.Cause
		copy.Cause = &s
	}
	e.reports.status = &copy
}
func decodeUsageRows[T any](raw []any) ([]T, error) {
	rows, err := reportmodel.DecodeRows[T](raw)
	if err != nil {
		return nil, err
	}
	return rows, nil
}
func engineRows[T any](ctx context.Context, e *Engine, sql string) ([]T, error) {
	ch := e.chRead(ctx)
	if ch == nil {
		return []T{}, nil
	}
	raw, err := ch.queryValues(ctx, sql)
	if err != nil {
		return nil, err
	}
	return decodeUsageRows[T](raw)
}
func cloneTotals(rows []SessionTotals) []SessionTotals { return append([]SessionTotals{}, rows...) }
func (e *Engine) rememberTotals(key totalsKey, gen uint64, rows []SessionTotals) {
	now := time.Now()
	e.reports.memo = &totalsMemo{key, gen, now, cloneTotals(rows)}
	if e.reports.last == nil {
		e.reports.last = map[totalsKey]lastTotals{}
	}
	e.reports.last[key] = lastTotals{now, e.now().UTC().Format("2006-01-02"), gen, cloneTotals(rows)}
	if len(e.reports.last) > 16 {
		var oldest totalsKey
		var at time.Time
		for k, v := range e.reports.last {
			if at.IsZero() || v.saved.Before(at) {
				oldest = k
				at = v.saved
			}
		}
		delete(e.reports.last, oldest)
	}
}
func (e *Engine) SessionTotals(ctx context.Context, days uint32, ottoOnly bool) ([]SessionTotals, error) {
	return e.SessionTotalsShared(ctx, days, ottoOnly)
}

// The lock spans the scan, and the generation is captured before it. A record
// accepted during a scan therefore forces the next caller to refresh.
func (e *Engine) SessionTotalsShared(ctx context.Context, days uint32, ottoOnly bool) ([]SessionTotals, error) {
	e.reports.mu.Lock()
	defer e.reports.mu.Unlock()
	key := totalsKey{days, ottoOnly}
	gen := e.UsageGeneration()
	if m := e.reports.memo; m != nil && m.key == key && m.generation == gen && time.Since(m.at) < 5*time.Second {
		return cloneTotals(m.rows), nil
	}
	rows, err := engineRows[SessionTotals](ctx, e, reportmodel.SessionTotalsSQL(days, ottoOnly))
	if err != nil {
		return nil, err
	}
	e.rememberTotals(key, gen, rows)
	return cloneTotals(rows), nil
}
func sessionsSQL(cond string, limit uint32, dominant bool) string {
	model := "any(model)"
	if dominant {
		model = "topK(1)(model)[1]"
	}
	return fmt.Sprintf(`SELECT session_id,
                    any(workspace_id) AS workspace_id,
                    any(provider) AS provider,
                    %s AS model,
                    count() AS events,
                    sum(input_tokens) AS input_tokens,
                    sum(output_tokens) AS output_tokens,
                    sum(cache_read_tokens) AS cache_read_tokens,
                    sum(cache_write_tokens) AS cache_write_tokens,
                    sum(input_tokens + output_tokens + cache_read_tokens + cache_write_tokens) AS total_tokens,
                    round(sum(cost_usd), 6) AS cost_usd,
                    toString(max(ts)) AS last_active
             FROM usage_accounted
             WHERE %s
             GROUP BY session_id
             ORDER BY total_tokens DESC, events DESC
             LIMIT %d`, model, cond, limit)
}
func summaryEmpty(days uint32, scope UsageScope) UsageSummary {
	return UsageSummary{Days: days, Scope: scope.Label(), Providers: []ProviderUsage{}, Daily: []DailyUsage{}, Sessions: []SessionUsage{}, ByKind: []FeatureUsage{}, Models: []ModelUsage{}, DailyModels: []DailyModelUsage{}}
}
func decodeSummary[T any](raw []any) []T {
	out := []T{}
	for _, v := range raw {
		row, err := reportmodel.DecodeValue[T](v)
		if err != nil {
			slog.Warn("usage: decode summary row", "error", err)
			continue
		}
		out = append(out, row)
	}
	return out
}
func (e *Engine) Summary(ctx context.Context, days uint32, ottoOnly bool) (UsageSummary, error) {
	return e.SummaryScoped(ctx, days, ottoOnly, reportmodel.AllScope())
}
func (e *Engine) SummaryScoped(ctx context.Context, days uint32, ottoOnly bool, scope UsageScope) (UsageSummary, error) {
	out := summaryEmpty(days, scope)
	ch := e.chRead(ctx)
	if ch == nil {
		return out, nil
	}
	cond := fmt.Sprintf("event_date >= today() - %d %s %s", reportmodel.Since(days), reportmodel.WorkspaceFilter(ottoOnly), scope.Filter())
	var grouped []any
	var sessions []SessionUsage
	if scope.IsAll() {
		var totals []SessionTotals
		var first, second error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); totals, first = e.SessionTotalsShared(ctx, days, ottoOnly) }()
		go func() { defer wg.Done(); grouped, second = ch.queryValues(ctx, reportmodel.GroupedSQL(cond)) }()
		wg.Wait()
		if first != nil {
			return out, first
		}
		if second != nil {
			return out, second
		}
		sessions = reportmodel.TopSessions(totals, 50)
	} else {
		batch, err := ch.queryValuesBatch(ctx, []string{sessionsSQL(cond, 50, false), reportmodel.GroupedSQL(cond)})
		if err != nil {
			return out, err
		}
		sessions = decodeSummary[SessionUsage](batch[0])
		grouped = batch[1]
	}
	out.Providers, out.Daily, out.Models, out.DailyModels = reportmodel.SummaryRollups(decodeSummary[reportmodel.DayModelRow](grouped))
	out.Sessions = sessions
	for _, p := range out.Providers {
		out.TotalEvents += p.Events
		out.TotalInputTokens += p.InputTokens
		out.TotalOutputTokens += p.OutputTokens
		out.TotalCacheReadTokens += p.CacheReadTokens
		out.TotalCacheWriteTokens += p.CacheWriteTokens
		out.TotalTokens += p.TotalTokens
		out.TotalCostUSD += p.CostUSD
	}
	return out, nil
}
func (e *Engine) Report(ctx context.Context, days uint32, ottoOnly bool, scope UsageScope) (UsageReport, error) {
	return e.ReportWith(ctx, days, ottoOnly, scope, reportmodel.DefaultReportOptions())
}
func (e *Engine) ReportWith(ctx context.Context, days uint32, ottoOnly bool, scope UsageScope, options ReportOptions) (UsageReport, error) {
	now, _ := chronotime.FromTime(e.now())
	out := UsageReport{Days: days, GeneratedAt: now.RFC3339(), PricedAsOf: pricing.PricedAsOf, Scope: scope.Label(), OttoOnly: ottoOnly, Daily: []DailyUsage{}, Monthly: []reportmodel.MonthlyUsage{}, Models: []ModelUsage{}, DailyModels: []DailyModelUsage{}, Sessions: []SessionUsage{}}
	ch := e.chRead(ctx)
	if ch == nil {
		return out, nil
	}
	cond := fmt.Sprintf("event_date >= today() - %d %s %s", reportmodel.Since(days), reportmodel.WorkspaceFilter(ottoOnly), scope.Filter())
	limit := max(uint32(1), min(options.SessionsLimit, reportmodel.ReportSessionLimit))
	batch, err := ch.queryValuesBatch(ctx, []string{reportmodel.GroupedSQL(cond), sessionsSQL(cond, limit, true)})
	if err != nil {
		return out, err
	}
	grouped, err := decodeUsageRows[reportmodel.DayModelRow](batch[0])
	if err != nil {
		return out, err
	}
	out.Sessions, err = decodeUsageRows[SessionUsage](batch[1])
	if err != nil {
		return out, err
	}
	if rollup := e.options.ReportRollup; rollup != nil && UsageReportWorkerEligible(grouped) {
		if report, ok := rollup(ctx, grouped, options.DailyModels); ok {
			out.Totals, out.Daily, out.Monthly = report.Totals, report.Daily, report.Monthly
			out.Models, out.DailyModels = report.Models, report.DailyModels
			return out, nil
		}
	}
	return completeNativeAdvancedReport(out, grouped, options.DailyModels)
}
func (e *Engine) FeatureUsage(ctx context.Context, days uint32, ottoOnly bool, classify func(*SessionTotals) string) ([]FeatureUsage, error) {
	totals, err := e.SessionTotalsShared(ctx, days, ottoOnly)
	if err != nil {
		return nil, err
	}
	buckets := map[string]FeatureUsage{}
	for _, t := range totals {
		k := classify(&t)
		b := buckets[k]
		b.Feature = k
		b.Events += t.Events
		b.InputTokens += t.InputTokens
		b.OutputTokens += t.OutputTokens
		b.CacheReadTokens += t.CacheReadTokens
		b.CacheWriteTokens += t.CacheWriteTokens
		b.TotalTokens += t.TotalTokens
		b.CostUSD += t.CostUSD
		b.Sessions++
		buckets[k] = b
	}
	out := []FeatureUsage{}
	for _, b := range buckets {
		b.CostUSD = reportmodel.Round6(b.CostUSD)
		out = append(out, b)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TotalTokens == out[j].TotalTokens {
			return floatTotalGreater(out[i].CostUSD, out[j].CostUSD)
		}
		return out[i].TotalTokens > out[j].TotalTokens
	})
	return out, nil
}

// Rust f64::total_cmp orders signed zero (and NaN bit patterns) rather than
// treating all ordinary-comparison ties as equal.
func floatTotalGreater(a, b float64) bool {
	key := func(v float64) uint64 {
		n := math.Float64bits(v)
		if n>>63 != 0 {
			return ^n
		}
		return n | (uint64(1) << 63)
	}
	return key(a) > key(b)
}
