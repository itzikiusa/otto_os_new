//go:build !otto_usage_report_plugin_only

package usage

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/usage/reportmodel"
)

const testNativeAdvancedReport = true

func TestReportWorkerProjectsOnlyScopedBatchedRowsAndFallsBackInPlace(t *testing.T) {
	ctx := context.Background()
	var queries atomic.Int32
	var sparse atomic.Bool
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sql := string(body)
		queries.Add(1)
		if !strings.Contains(sql, "workspace_id != 'external'") || !strings.Contains(sql, "session_id IN ('scoped-only')") {
			t.Error("report loosened its host scope", sql)
		}
		if !strings.Contains(sql, "GROUP BY event_date, provider, model") {
			io.WriteString(w, reportSessionRow+"\n")
			return
		}
		row := reportGroupRow
		if sparse.Load() {
			row = strings.Replace(row, `"total_tokens":100,"cost_usd":0.1234567`, `"total_tokens":0,"cost_usd":0`, 1)
		}
		io.WriteString(w, row+"\n")
	}))
	e := &Engine{ch: ch}
	scope := reportmodel.SessionsScope([]string{"scoped-only"})
	opts := reportmodel.ReportOptions{SessionsLimit: 1, DailyModels: true}
	e.options.Now = func() time.Time { return time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC) }
	native, err := e.ReportWith(ctx, 30, true, scope, opts)
	if err != nil || native.Scope != "own" || len(native.Sessions) != 1 || len(native.DailyModels) != 1 {
		t.Fatal(native, err)
	}

	calls := 0
	e.options.ReportRollup = func(_ context.Context, groups []reportmodel.DayModelRow, include bool) (ReportProjection, bool) {
		calls++
		if len(groups) != 1 || groups[0].TotalTokens != 100 || !include {
			t.Fatal("incorrect authorized worker input", groups, include)
		}
		if calls == 2 {
			return ReportProjection{}, false
		}
		want := native.Totals
		want.CostUSD = 17 // Proves successful worker output is consumed.
		return ReportProjection{Totals: want, Daily: native.Daily, Monthly: native.Monthly,
			Models: native.Models, DailyModels: native.DailyModels}, true
	}
	mounted, err := e.ReportWith(ctx, 30, true, scope, opts)
	if err != nil || calls != 1 || mounted.Totals.CostUSD != 17 ||
		mounted.Scope != native.Scope || len(mounted.Sessions) != 1 || mounted.Sessions[0] != native.Sessions[0] {
		t.Fatal("worker and host ownership diverged", mounted, calls, err)
	}
	fallback, err := e.ReportWith(ctx, 30, true, scope, opts)
	if err != nil || calls != 2 || fallback.Totals != native.Totals || queries.Load() != 6 {
		t.Fatal("worker refusal must reuse the authorized query results", fallback, calls, queries.Load(), err)
	}

	sparse.Store(true)
	legacy, err := e.ReportWith(ctx, 30, true, scope, opts)
	if err != nil || calls != 2 || len(legacy.Models) != 1 || len(legacy.DailyModels) != 1 || queries.Load() != 8 {
		t.Fatal("legacy zero rows must retain native semantics", legacy, calls, queries.Load(), err)
	}
}
