package usage

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"testing"
	"time"
)

// Coordinator-only real-engine gate: explicit existing executable and fresh
// t.TempDir(), never a daemon/user profile. No discovery or downloads in this test.
func TestCoordinatorRealClickHousePhaseOne(t *testing.T) {
	bin := os.Getenv("OTTO_USAGE_TEST_CLICKHOUSE")
	if bin == "" {
		t.Skip("coordinator-only: set explicit existing OTTO_USAGE_TEST_CLICKHOUSE")
	}
	info, err := os.Stat(bin)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("explicit binary not a regular file: %v", err)
	}
	config := DefaultConfig()
	config.ClickHousePath = &bin
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	e := StartEngine(ctx, config, t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return bin, nil }})
	defer e.Close()
	if err = e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if !e.Available() {
		t.Fatal("real engine unavailable")
	}
	if err = e.Exec(ctx, "CREATE TABLE usage_phase_one_probe (value UInt64) ENGINE=Memory"); err != nil {
		t.Fatal(err)
	}
	if err = e.InsertNDJSON(ctx, "usage_phase_one_probe", "{\"value\":18446744073709551615}\n"); err != nil {
		t.Fatal(err)
	}
	rows, err := e.QueryRows(ctx, "SELECT value FROM usage_phase_one_probe")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if rows[0].(map[string]any)["value"] != json.Number("18446744073709551615") {
		t.Fatal(rows)
	}
	waitMaintenanceFixture(t, e)
	ch := e.ClickHouse()
	lease, err := ch.WakeBackground(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if parked, err := ch.MaybePark(ctx, 0); parked || err != nil {
		t.Fatal("leased server parked", parked, err)
	}
	lease.Close()
	if parked, err := ch.MaybePark(ctx, 0); !parked || err != nil {
		t.Fatal("real park failed", parked, err)
	}
	if wrote, err := ch.InsertNDJSONBackground(ctx, "usage_phase_one_probe", "{\"value\":7}\n"); wrote || err != nil {
		t.Fatal("background woke server", wrote, err)
	}
	// Memory-engine fixture data vanishes on restart; durable source schemas stay.
	if _, err = e.QueryRows(ctx, "SELECT count() AS n FROM usage_accounted"); err != nil {
		t.Fatal("foreground wake/schema durability", err)
	}
	if ch.Stats().Parks != 1 || ch.Stats().Restarts != 1 {
		t.Fatal(ch.Stats())
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if e.Available() {
		t.Fatal("closed engine remains available")
	}
}

func TestCoordinatorRealClickHouseDurableReplayPhaseTwo(t *testing.T) {
	bin := os.Getenv("OTTO_USAGE_TEST_CLICKHOUSE")
	if bin == "" {
		t.Skip("coordinator-only: set explicit existing OTTO_USAGE_TEST_CLICKHOUSE")
	}
	info, err := os.Stat(bin)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("explicit binary not a regular file: %v", err)
	}
	config := DefaultConfig()
	config.ClickHousePath = &bin
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	e := StartEngine(ctx, config, dir, EngineOptions{Locate: func(*string) (string, error) { return bin, nil }})
	defer e.Close()
	if err = e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	ev := Event{WorkspaceID: "private-validation", SessionID: "durable-replay", Provider: "fixture", Kind: "completion", InputTokens: 1000}
	if err = e.CommitIngestion(ctx, []byte(`{"offset":123}`), []Event{ev}); err != nil {
		t.Fatal(err)
	}
	j, err := e.getJournal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := j.Pending(ctx, 100)
	if err != nil || len(pending) != 1 {
		t.Fatal(pending, err)
	}
	payload, err := json.Marshal(pending[0])
	if err != nil {
		t.Fatal(err)
	}
	// Model crash after confirmed INSERT and before SQLite acknowledgement:
	// source replay must carry the original event ID and FINAL must count it once.
	if err = e.ClickHouse().InsertNDJSON(ctx, "usage_events_durable", string(payload)); err != nil {
		t.Fatal(err)
	}
	if err = e.FlushIngestion(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := e.PendingIngestion(ctx); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	rows, err := e.QueryRows(ctx, "SELECT count() AS n, sum(input_tokens) AS tokens FROM usage_accounted WHERE session_id='durable-replay'")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	m := rows[0].(map[string]any)
	if m["n"] != json.Number("1") || m["tokens"] != json.Number("1000") {
		t.Fatal("durable replay charged twice", rows)
	}
	e.Record(Event{WorkspaceID: "private-validation", SessionID: "legacy-drain", Provider: "fixture", Kind: "completion", InputTokens: 7})
	if !e.FlushLegacy(ctx, true) {
		t.Fatal("real writer read barrier timed out")
	}
	rows, err = e.QueryRows(ctx, "SELECT sum(input_tokens) AS tokens FROM usage_events WHERE session_id='legacy-drain'")
	if err != nil || len(rows) != 1 || rows[0].(map[string]any)["tokens"] != json.Number("7") {
		t.Fatal(rows, err)
	}
	waitMaintenanceFixture(t, e)
	if parked, err := e.ClickHouse().MaybePark(ctx, 0); !parked || err != nil {
		t.Fatal("real server did not park", parked, err)
	}
	if err = e.StoreMetric(ctx, Metric{CPUPct: 12.5, MemUsedMB: 256, ActiveSessions: 1}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.FlushMetrics(ctx); n != 0 || err != nil {
		t.Fatal("parked metrics wrote", n, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen only the same private test store: final shutdown metrics must be
	// durable, rather than merely removed from the in-memory buffer.
	reopened := StartEngine(ctx, config, dir, EngineOptions{Locate: func(*string) (string, error) { return bin, nil }})
	defer reopened.Close()
	if err = reopened.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err = reopened.QueryRows(ctx, "SELECT count() AS n, any(cpu_pct) AS cpu FROM system_metrics")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	m = rows[0].(map[string]any)
	if m["n"] != json.Number("1") || m["cpu"] != json.Number("12.5") {
		t.Fatal("shutdown metrics lost", rows)
	}
}

func TestCoordinatorRealClickHouseReportsPhaseThree(t *testing.T) {
	bin := os.Getenv("OTTO_USAGE_TEST_CLICKHOUSE")
	if bin == "" {
		t.Skip("coordinator-only: set explicit existing OTTO_USAGE_TEST_CLICKHOUSE")
	}
	info, err := os.Stat(bin)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("explicit binary not regular", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg := DefaultConfig()
	cfg.ClickHousePath = &bin
	e := StartEngine(ctx, cfg, t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return bin, nil }})
	defer e.Close()
	if err = e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	events := []Event{{WorkspaceID: "owned", SessionID: "mine", Provider: "claude", Model: "claude-haiku-4-5", Kind: "completion", InputTokens: 10, OutputTokens: 20, CacheReadTokens: 30, CacheWriteTokens: 40, CostUSD: 0.25, StoryID: "private-story"}, {WorkspaceID: "external", SessionID: "outside", Provider: "codex", Model: "gpt-5", Kind: "completion", InputTokens: 5, CostUSD: 0.1}}
	if err = e.CommitIngestion(ctx, []byte(`{"phase":3}`), events); err != nil {
		t.Fatal(err)
	}
	summary, err := e.Summary(ctx, 30, false)
	if err != nil || summary.TotalTokens != 105 || summary.TotalEvents != 2 || len(summary.Sessions) != 2 {
		t.Fatal(summary, err)
	}
	own := reportmodel.SessionsScope([]string{"mine"})
	report, err := e.ReportWith(ctx, 30, true, own, reportmodel.ReportOptions{SessionsLimit: 1, DailyModels: true})
	if testNativeAdvancedReport {
		if err != nil || report.Totals.TotalTokens != 100 || report.Totals.CostUSD != 0.25 || len(report.Sessions) != 1 || report.Sessions[0].SessionID != "mine" || len(report.DailyModels) != 1 {
			t.Fatal(report, err)
		}
	} else if !errors.Is(err, ErrAdvancedReportUnavailable) {
		t.Fatal("expected disabled native report alongside available summary, totals and budgets", report, err)
	}
	attribution, err := e.Attribution(ctx, reportmodel.Story, 30)
	if err != nil || len(attribution) != 1 || attribution[0].Key != "private-story" || attribution[0].Tokens != 100 {
		t.Fatal(attribution, err)
	}
	if row := e.SessionTotalsFor(ctx, "mine", nil); row == nil || row.TotalTokens != 100 {
		t.Fatal(row)
	}
	forecast := e.Forecast(ctx, ForecastReq{Provider: "claude", Feature: "review", EstTokens: pointerU64(1000)})
	if forecast.ProjectedCostUSD != pricing.EstimateCost("claude-haiku-4-5", 500, 500, 0, 0) {
		t.Fatal(forecast)
	}
	// Use a real scan to seed the source parked budget fallback, then accept
	// additional durable spend while parked. Admission must wake/deliver it.
	if _, err = e.SessionTotalsForBudget(ctx, 30, false); err != nil {
		t.Fatal(err)
	}
	waitMaintenanceFixture(t, e)
	ch := e.ClickHouse()
	if parked, err := ch.MaybePark(ctx, 0); err != nil || !parked {
		t.Fatal(parked, err)
	}
	if rows, err := e.SessionTotalsForBudget(ctx, 30, false); err != nil || len(rows) != 2 || !ch.Parked() {
		t.Fatal(rows, err)
	}
	if err = e.CommitIngestion(ctx, []byte(`{"phase":3,"spend":true}`), []Event{{WorkspaceID: "owned", SessionID: "mine", Provider: "claude", Kind: "completion", InputTokens: 7}}); err != nil {
		t.Fatal(err)
	}
	rows, err := e.SessionTotalsForBudget(ctx, 30, false)
	if err != nil || ch.Parked() {
		t.Fatal(rows, err)
	}
	var total uint64
	for _, row := range rows {
		total += row.TotalTokens
	}
	if total != 112 {
		t.Fatal(rows)
	}
	status := e.Status(ctx)
	if !status.Available || status.UsageRows != 3 || status.DiskBytes == 0 || status.Version == nil {
		t.Fatal(status)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
}
func pointerU64(n uint64) *uint64 { return &n }
