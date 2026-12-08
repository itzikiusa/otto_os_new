//go:build darwin && cgo && otto_telemetry_real

package telemetrycollector

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"otto/internal/usage"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

//go:embed testdata/source25-assertions.json
var source25Originals []byte

type source25Receipt struct {
	Index       int    `json:"index"`
	SourceRef   string `json:"source_ref"`
	Expression  string `json:"expression"`
	SHA256      string `json:"sha256"`
	Invocations int    `json:"invocations"`
	Completed   bool   `json:"completed"`
	Passed      bool   `json:"passed"`
}

// This lane uses ONLY public managed Start and its real resource sampler for
// initial readiness. No direct producer, seeded resource, readiness flag or
// schema helper is installed. Every source bound/sleep remains below.
func TestCoordinatorRealTelemetrySource25(t *testing.T) {
	if unix.Getpgrp() != os.Getpid() {
		t.Fatal("explicit independent watchdog/session leader required before binary execution")
	}
	root := realDirectory(t, "OTTO_TELEMETRY_TEST_ROOT")
	reportDir := realDirectory(t, "OTTO_TELEMETRY_TEST_REPORT")
	marker, err := os.ReadFile(filepath.Join(root, "fixture-owner.json"))
	if err != nil {
		t.Fatal(err)
	}
	var owner struct {
		Nonce string `json:"nonce"`
		UID   uint32 `json:"uid"`
	}
	if json.Unmarshal(marker, &owner) != nil || owner.Nonce != realRequired(t, "OTTO_TELEMETRY_TEST_NONCE") || owner.UID != uint32(os.Getuid()) {
		t.Fatal("private fixture ownership marker mismatch")
	}
	if realRequired(t, "OTTO_TELEMETRY_TEST_OTEL_RELEASE") != collectorVersion {
		t.Fatal("selected release mismatch")
	}
	otel := realVerifiedBinary(t, "OTTO_TELEMETRY_TEST_OTEL", "OTTO_TELEMETRY_TEST_OTEL_SHA256", collectorVersion)
	chbin := realVerifiedBinary(t, "OTTO_TELEMETRY_TEST_CLICKHOUSE", "OTTO_TELEMETRY_TEST_CLICKHOUSE_SHA256", realRequired(t, "OTTO_TELEMETRY_TEST_CLICKHOUSE_VERSION"))
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	f := &realFixture{t: t, reportName: "source25", root: root, reportDir: reportDir, telemetryDir: filepath.Join(root, "data", "telemetry"), inspector: inspector, report: realFixtureReport{Lane: "source25", Scope: "original25 actual native isolated source case; absent UI, no Wails attribution", Binaries: map[string]realFixtureBinary{"otel": otel, "clickhouse": chbin}, Phases: map[string]any{}, Cleanup: map[string]any{}}}
	t.Cleanup(f.cleanup)
	rows := []source25Receipt{}
	if err = json.Unmarshal(source25Originals, &rows); err != nil || len(rows) != 25 {
		t.Fatal("source25 assertion provenance", err)
	}
	for i := range rows {
		if rows[i].Index != i+1 {
			t.Fatal("source25 order")
		}
	}
	save := func() { f.phase("source_assertions", rows) }
	check := func(index int, passed bool, detail any) {
		t.Helper()
		r := &rows[index-1]
		r.Invocations++
		r.Passed = passed
		r.Completed = passed
		save()
		if !passed {
			f.phase("failed-source-row", map[string]any{"row": index, "detail": detail})
			t.Fatalf("source25 row%d failed: %v", index, detail)
		}
	}
	finish := func(index int) { rows[index-1].Completed = true; rows[index-1].Passed = true; save() }
	f.receipt("fixture", processidentity.PID(os.Getpid()))
	save()
	previous := http.DefaultTransport
	http.DefaultTransport = realLoopbackOnly{previous}
	defer func() { http.DefaultTransport = previous }()
	realStageCollector(t, f.telemetryDir, otel)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	sleep := func(d time.Duration) {
		t.Helper()
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	cfg.SampleIntervalSecs = 2
	uc := usage.DefaultConfig()
	uc.ClickHousePath = &chbin.Path
	f.engine = usage.StartEngine(ctx, uc, filepath.Join(root, "data", "usage"), usage.EngineOptions{Locate: func(*string) (string, error) { return chbin.Path, nil }})
	ready, readyCancel := context.WithTimeout(ctx, 30*time.Second)
	err = f.engine.WaitReady(ready)
	readyCancel()
	check(1, err == nil, err)
	if pid := f.engine.ClickHouse().PID(); pid != nil {
		f.receipt("usage", processidentity.PID(*pid))
	} else {
		t.Fatal("actual usage PID absent")
	}
	f.service, err = Start(ctx, f.engine, filepath.Join(root, "data"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for !f.service.Status().CollectorReady && time.Since(start) < 360*time.Second {
		sleep(time.Second)
	}
	check(2, f.service.Status().CollectorReady, f.service.Status())
	f.phase("initial-sampling-driven-readiness", f.service.Status())
	id := telemetry.NewSpanRecord("http.server", "server", 250).TraceID
	for i := 0; i < 4; i++ {
		span := telemetry.NewSpanRecord("http.server", "server", 250)
		span.TraceID = id
		span.Status = "error"
		check(3, f.service.TryRecord(span), i)
	}
	f.service.RequestFlush()
	start = time.Now()
	for {
		n := realCount(t, ctx, f.engine, "SELECT count() n FROM otto_telemetry.otel_traces")
		if n >= 4 {
			finish(4)
			break
		}
		check(4, time.Since(start) < 30*time.Second, "traces not delivered")
		sleep(500 * time.Millisecond)
	}
	sleep(4 * time.Second)
	for _, table := range []string{"otel_logs", "otel_metrics_gauge", "operation_minutes", "resource_minutes"} {
		check(5, realCount(t, ctx, f.engine, "SELECT count() n FROM otto_telemetry."+table) > 0, table)
	}
	trace, err := f.service.Trace(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	check(6, len(trace) == 4, len(trace))
	overview, err := f.service.Overview(ctx, 24)
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Operations) == 0 {
		t.Fatal("overview operation absent")
	}
	check(7, overview.Operations[0].Count == 4, overview.Operations)
	check(8, overview.Operations[0].Errors == 4, overview.Operations)
	check(9, len(overview.Resources) > 0, overview.Resources)
	f.phase("genuine-resource-points-no-ui-claim", overview.Resources)
	recommendations, err := f.service.Analyze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check(10, len(recommendations) == 1, recommendations)
	check(11, recommendations[0].Count == 4, recommendations[0])
	if err = f.service.Dismiss(ctx, recommendations[0].ID); err != nil {
		t.Fatal(err)
	}
	recommendations, err = f.service.Analyze(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check(12, len(recommendations) == 0, recommendations)
	captured := f.engine.ClickHouse()
	start = time.Now()
	for {
		parked, e := captured.MaybePark(ctx, 0)
		if e != nil {
			t.Fatal(e)
		}
		if parked {
			finish(13)
			break
		}
		check(13, time.Since(start) < 40*time.Second, "telemetry must release ClickHouse between flushes")
		sleep(500 * time.Millisecond)
	}
	delivered := func(name string) bool {
		rs, e := f.engine.QueryRows(ctx, "SELECT count() n FROM otto_telemetry.otel_traces WHERE SpanName='"+name+"'")
		return e == nil && len(rs) > 0 && rowNumber(rs[0], "n") > 0
	}
	check(14, f.service.TryRecord(telemetry.NewSpanRecord("after.park", "server", 120)), "after.park")
	sleep(3 * time.Second)
	check(15, captured.Parked(), "buffering must not wake ClickHouse")
	f.service.RequestFlush()
	start = time.Now()
	for !(f.service.Status().LastError == nil && delivered("after.park")) {
		check(16, time.Since(start) < 60*time.Second, f.service.Status())
		sleep(time.Second)
	}
	finish(16)
	if err = captured.Close(); err != nil {
		t.Fatal(err)
	}
	check(17, f.service.TryRecord(telemetry.NewSpanRecord("after.recovery", "server", 120)), "after.recovery")
	f.service.RequestFlush()
	start = time.Now()
	for !delivered("after.recovery") {
		check(18, time.Since(start) < 120*time.Second, f.service.Status())
		sleep(time.Second)
	}
	finish(18)
	profiling := cfg
	profiling.NativeProfiling = true
	if err = f.service.Configure(ctx, profiling); err != nil {
		t.Fatal(err)
	}
	profile, err := f.service.Profile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	check(19, len(profile.Frames) > 0, "native frames absent")
	safe := true
	for _, frame := range profile.Frames {
		safe = safe && !strings.Contains(frame, "/") && !strings.Contains(frame, "0x")
	}
	check(20, safe, "unsafe native frame")
	latest := f.service.LatestProfile()
	check(21, latest != nil && latest.CapturedAt == profile.CapturedAt, "persisted profile mismatch")
	_, err = f.service.Profile(ctx)
	check(22, err != nil, "profile cooldown missing")
	f.phase("sanitized-native-profile", profile)
	changed := cfg
	changed.TracesDays = 2
	changed.LogsDays = 3
	changed.MetricsDays = 8
	if err = f.service.Configure(ctx, changed); err != nil {
		t.Fatal(err)
	}
	f.service.RequestFlush()
	sleep(30 * time.Second)
	ddl, err := f.engine.QueryRows(ctx, "SELECT name,create_table_query FROM system.tables WHERE database='otto_telemetry' AND name IN ('otel_traces','otel_logs','otel_metrics_gauge','operation_minutes','resource_minutes')")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, row := range ddl {
		name := rowString(row, "name")
		expected := "toIntervalDay(8)"
		switch name {
		case "otel_traces", "operation_minutes":
			expected = "toIntervalDay(2)"
		case "otel_logs":
			expected = "toIntervalDay(3)"
		}
		check(23, strings.Contains(rowString(row, "create_table_query"), expected), row)
		seen[name] = true
	}
	for _, name := range []string{"otel_traces", "otel_logs", "otel_metrics_gauge", "operation_minutes", "resource_minutes"} {
		if !seen[name] {
			t.Fatal("required TTL table absent", name)
		}
	}
	f.phase("actual-retention-ddl", ddl)
	if err = f.service.Configure(ctx, telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	check(24, !f.service.Status().CollectorReady, f.service.Status())
	// This is deliberately immediate, before Close and without extra polling.
	parked, err := f.engine.ClickHouse().MaybePark(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	check(25, parked, "disable must release lease")
	if err = f.service.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.service.ShutdownComplete() {
		t.Fatal("source service not joined")
	}
	for _, row := range rows {
		if !row.Completed || !row.Passed {
			t.Fatal("source row incomplete", row.Index)
		}
	}
	if rows[2].Invocations != 4 || rows[4].Invocations != 4 || rows[22].Invocations != 5 {
		t.Fatal("source loop invocation count mismatch", fmt.Sprint(rows))
	}
	f.phase("source25-complete", true)
}
