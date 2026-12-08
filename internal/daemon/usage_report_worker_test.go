package daemon

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"otto/internal/spa"
	"otto/internal/usage"
	"otto/internal/usage/reportmodel"
)

func TestInstalledUsageReportWorkerExactRC19Projection(t *testing.T) {
	verifyInstalledUsageReportProjection(t, func(packages *spa.FirstPartyPluginUI, lookup func(string) (string, bool), tempDir string) usage.ReportRollupFunc {
		// This assertion is about attestation and projection, independent of CI scheduling.
		return installedUsageReportRollupWithLimit(packages, lookup, tempDir, 2*time.Second)
	})
}

func TestInstalledUsageReportWorkerExactRC19StockDeadline(t *testing.T) {
	if os.Getenv("OTTO_TEST_USAGE_STOCK_DEADLINE") != "1" {
		t.Skip("set OTTO_TEST_USAGE_STOCK_DEADLINE=1 for the 250 ms production-cap check on a quiet host")
	}
	verifyInstalledUsageReportProjection(t, installedUsageReportRollup)
}

func verifyInstalledUsageReportProjection(t *testing.T, mount func(*spa.FirstPartyPluginUI, func(string) (string, bool), string) usage.ReportRollupFunc) {
	t.Helper()
	root := os.Getenv("OTTO_TEST_USAGE_ACTIVE_ROOT")
	if root == "" {
		t.Skip("set OTTO_TEST_USAGE_ACTIVE_ROOT to the attested RC.19 active root")
	}
	plugins := spa.NewFirstPartyPluginUI(root)
	pkg, ok := plugins.ResolveActive("usage")
	if !ok || pkg.Worker.SHA256 != usageReportWorkerSHA {
		t.Fatal("exact Usage RC.19 worker is missing")
	}
	on := func(key string) (string, bool) { return "1", key == envUsageReportWorker }
	off := func(string) (string, bool) { return "0", true }
	temp := t.TempDir()
	if mount(plugins, off, temp) != nil {
		t.Fatal("disabled worker was admitted")
	}
	rollup := mount(plugins, on, temp)
	if rollup == nil {
		t.Fatal("enabled Usage report worker was not admitted")
	}
	groups := []reportmodel.DayModelRow{
		{Day: "2026-10-31", Provider: "codex", Model: "same", TotalTokens: 40, OutputTokens: 40, Events: 2, CostUSD: 0.0000095},
		{Day: "2026-11-01", Provider: "claude", Model: "same", TotalTokens: 40, InputTokens: 25, CacheReadTokens: 10, CacheWriteTokens: 5, Events: 2, CostUSD: 0.000005},
		{Day: "2026-11-01", Provider: "codex", Model: "same", TotalTokens: 1, InputTokens: 1, Events: 1, CostUSD: 0.000005},
	}
	for _, include := range []bool{false, true} {
		_, daily, models, cells := reportmodel.SummaryRollups(groups)
		want := usage.ReportProjection{Daily: daily, Monthly: []reportmodel.MonthlyUsage{
			{Month: "2026-10", Events: 2, OutputTokens: 40, TotalTokens: 40, CostUSD: 0.000010},
			{Month: "2026-11", Events: 3, InputTokens: 26, CacheReadTokens: 10, CacheWriteTokens: 5, TotalTokens: 41, CostUSD: 0.000010},
		}, Models: models, DailyModels: []reportmodel.DailyModelUsage{}}
		if include {
			want.DailyModels = cells
		}
		for _, day := range daily {
			want.Totals.Add(reportmodel.TokenTotals{InputTokens: day.InputTokens, OutputTokens: day.OutputTokens,
				CacheReadTokens: day.CacheReadTokens, CacheWriteTokens: day.CacheWriteTokens, TotalTokens: day.TotalTokens, CostUSD: day.CostUSD})
		}
		want.Totals.CostUSD = reportmodel.Round6(want.Totals.CostUSD)
		started := time.Now()
		got, ok := rollup(context.Background(), groups, include)
		elapsed := time.Since(started)
		if !ok {
			t.Fatalf("include=%t: verified worker did not return a projection after %s", include, elapsed)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("include=%t: verified worker changed report\n got=%#v\nwant=%#v", include, got, want)
		}
		t.Logf("include=%t: verified worker projection accepted in %s", include, elapsed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, ok := rollup(ctx, groups, true); ok {
		t.Fatal("cancelled request used a worker result")
	}
	if matches, err := filepath.Glob(filepath.Join(temp, "otto-usage-report-*")); err != nil || len(matches) != 0 {
		t.Fatal("worker private launch directory survived", matches, err)
	}
}

func TestInstalledUsageReportEligibilityRetainsNativeCornerCases(t *testing.T) {
	row := reportmodel.DayModelRow{Day: "2026-10-31", Provider: "codex", Model: "π", TotalTokens: 10}
	if !usage.UsageReportWorkerEligible([]reportmodel.DayModelRow{row}) {
		t.Fatal("normal date and UTF-8 model declined")
	}
	for _, legacy := range []reportmodel.DayModelRow{
		{Day: "2026-10-31", TotalTokens: 0},
		{Day: "2026-10-31", TotalTokens: 10, CostUSD: -1},
		{Day: "2026-1-01", TotalTokens: 10},
		{Day: "2026-10-31", TotalTokens: 10, CostUSD: math.Inf(1)},
		{Day: "2026-10-31", TotalTokens: math.MaxUint64},
	} {
		if usage.UsageReportWorkerEligible([]reportmodel.DayModelRow{row, legacy}) {
			t.Fatal("legacy row must use native rollup", legacy)
		}
	}
}
