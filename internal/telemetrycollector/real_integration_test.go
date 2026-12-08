//go:build (darwin || linux) && cgo && otto_telemetry_real

package telemetrycollector

// Coordinator-only Lane A. This is a genuine binary/OTLP/schema/Service.Flush
// proof, NOT the original 25-assertion native-sampling/profile source case.
// Requested opt-in prerequisites fail closed; no skip/installer/PATH fallback.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"otto/internal/processidentity"
	"otto/internal/telemetry"
	"otto/internal/usage"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type realFixtureBinary struct{ Path, SHA256, Version string }
type realFixtureReport struct {
	Lane     string                       `json:"lane"`
	Scope    string                       `json:"scope"`
	Binaries map[string]realFixtureBinary `json:"binaries"`
	Phases   map[string]any               `json:"phases"`
	Cleanup  map[string]any               `json:"cleanup"`
}
type realFixture struct {
	reportName                    string
	t                             *testing.T
	root, reportDir, telemetryDir string
	engine                        *usage.Engine
	service                       *Service
	producer                      *Service
	managed                       *ManagedRuntime
	collector                     *Collector
	lease                         *usage.Lease
	inspector                     *processidentity.Inspector
	mu                            sync.Mutex
	report                        realFixtureReport
}

func realRequired(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("explicit %s is required; coordinator-only tagged gate", name)
	}
	return v
}
func realDirectory(t *testing.T, name string) string {
	t.Helper()
	v := realRequired(t, name)
	if !filepath.IsAbs(v) {
		t.Fatalf("%s must be absolute", name)
	}
	resolved, err := filepath.EvalSymlinks(v)
	if err != nil || resolved != filepath.Clean(v) {
		t.Fatalf("%s must be an existing canonical directory: %v", name, err)
	}
	info, err := os.Stat(v)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("%s requires private0700 directory: %v", name, err)
	}
	return v
}
func realVerifiedBinary(t *testing.T, pathEnv, hashEnv, version string) realFixtureBinary {
	t.Helper()
	path := realRequired(t, pathEnv)
	expected := realRequired(t, hashEnv)
	if !filepath.IsAbs(path) {
		t.Fatalf("%s must be absolute", pathEnv)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != filepath.Clean(path) {
		t.Fatalf("%s must be canonical: %v", pathEnv, err)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		t.Fatalf("%s not executable regular file: %v", pathEnv, err)
	}
	if len(expected) != 64 || strings.ToLower(expected) != expected {
		t.Fatalf("%s must be lowercase SHA256", hashEnv)
	}
	if _, err := hex.DecodeString(expected); err != nil {
		t.Fatal(err)
	}
	actual, err := hashFile(path)
	if err != nil || actual != expected {
		t.Fatalf("%s SHA256 mismatch: %v", pathEnv, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("verified binary --version: %v: %s", err, output)
	}
	if !regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(version) + `([^0-9.]|$)`).Match(output) {
		t.Fatalf("expected version %s, observed %s", version, output)
	}
	return realFixtureBinary{path, expected, strings.TrimSpace(string(output))}
}
func (f *realFixture) saveReport() {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, err := json.MarshalIndent(f.report, "", "  ")
	if err != nil {
		f.t.Error(err)
		return
	}
	name := f.reportName
	if name == "" {
		name = "lane-a"
	}
	pending := filepath.Join(f.reportDir, name+".pending.json")
	if err = os.WriteFile(pending, raw, 0600); err == nil {
		err = os.Rename(pending, filepath.Join(f.reportDir, name+".json"))
	}
	if err != nil {
		f.t.Error(err)
	}
}
func (f *realFixture) phase(name string, value any) {
	f.mu.Lock()
	f.report.Phases[name] = value
	f.mu.Unlock()
	f.saveReport()
}
func (f *realFixture) receipt(kind string, pid processidentity.PID) {
	f.t.Helper()
	b, err := f.inspector.InspectBasic(context.Background(), pid)
	if err != nil || b == nil {
		f.t.Fatalf("owned %s identity missing: %v", kind, err)
	}
	group, groupErr := unix.Getpgid(int(pid))
	if groupErr != nil || group != unix.Getpgrp() {
		f.t.Fatalf("owned %s escaped fixture process group: %v", kind, groupErr)
	}
	f.phase(kind+"-identity", map[string]any{"identity": b, "pgid": group})
}
func realStageCollector(t *testing.T, dir string, binary realFixtureBinary) {
	t.Helper()
	install := filepath.Join(dir, "collector-"+collectorVersion)
	if err := os.MkdirAll(install, 0700); err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(binary.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	target := filepath.Join(install, "otelcol-contrib")
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), source)
	closeErr := out.Close()
	if err = errors.Join(copyErr, closeErr); err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(h.Sum(nil)) != binary.SHA256 {
		t.Fatal("collector changed while staging")
	}
	if digest, err := hashFile(target); err != nil || digest != binary.SHA256 {
		t.Fatal("staged collector digest mismatch", err)
	}
	if err = os.WriteFile(filepath.Join(install, "binary.sha256"), []byte(binary.SHA256), 0600); err != nil {
		t.Fatal(err)
	}
}

type realLoopbackOnly struct{ base http.RoundTripper }

func (r realLoopbackOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	ip := net.ParseIP(req.URL.Hostname())
	if req.URL.Scheme != "http" || ip == nil || !ip.IsLoopback() {
		return nil, errors.New("unexpected non-loopback egress in telemetry fixture")
	}
	return r.base.RoundTrip(req)
}
func (f *realFixture) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	joined := true
	if f.service != nil {
		err := f.service.Close(ctx)
		complete := f.service.ShutdownComplete()
		f.report.Cleanup["service"] = map[string]any{"complete": complete, "error": fmt.Sprint(err)}
		if err != nil {
			f.t.Error(err)
		}
		joined = joined && complete
	}
	if f.producer != nil {
		if err := f.producer.Close(ctx); err != nil {
			f.t.Error(err)
		}
		joined = joined && f.producer.ShutdownComplete()
	}
	if f.collector != nil {
		err := f.collector.Stop(ctx)
		complete := f.collector.cleanupJoined()
		f.report.Cleanup["collector"] = map[string]any{"complete": complete, "error": fmt.Sprint(err)}
		if err != nil {
			f.t.Error(err)
		}
		joined = joined && complete
	}
	if f.managed != nil {
		err := f.managed.Close(ctx)
		complete := f.managed.cleanupJoined()
		f.report.Cleanup["managed"] = map[string]any{"complete": complete, "error": fmt.Sprint(err)}
		if err != nil {
			f.t.Error(err)
		}
		joined = joined && complete
	}
	if joined && f.lease != nil {
		f.lease.Close()
		f.lease = nil
	}
	// A failure receipt deliberately leaves usage alive for retained ownership;
	// the independent watchdog, not an unsafe finally block, owns escalation.
	if joined && f.engine != nil {
		err := f.engine.Close()
		f.report.Cleanup["usage_error"] = fmt.Sprint(err)
		if err != nil {
			joined = false
			f.t.Error(err)
		}
	}
	f.report.Cleanup["joined"] = joined
	f.saveReport()
	if !joined {
		f.t.Error("owned telemetry cleanup unjoined; independent watchdog required")
	}
}
func realCount(t *testing.T, ctx context.Context, e *usage.Engine, sql string) float64 {
	t.Helper()
	rows, err := e.QueryRows(ctx, sql)
	if err != nil || len(rows) != 1 {
		t.Fatalf("actual fixture query: rows=%v err=%v", rows, err)
	}
	return rowNumber(rows[0], "n")
}
func realWait(t *testing.T, ctx context.Context, budget time.Duration, label string, predicate func() bool) {
	t.Helper()
	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if predicate() {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(label, ctx.Err())
		case <-deadline.C:
			t.Fatal(label, "deadline exceeded")
		case <-tick.C:
		}
	}
}
func TestCoordinatorRealManagedTelemetryLaneA(t *testing.T) {
	if unix.Getpgrp() != os.Getpid() {
		t.Fatal("explicit independent watchdog/session leader required before any binary execution")
	}

	root := realDirectory(t, "OTTO_TELEMETRY_TEST_ROOT")
	reportDir := realDirectory(t, "OTTO_TELEMETRY_TEST_REPORT")
	nonce := realRequired(t, "OTTO_TELEMETRY_TEST_NONCE")
	marker, err := os.ReadFile(filepath.Join(root, "fixture-owner.json"))
	if err != nil {
		t.Fatal(err)
	}
	var owner struct {
		Nonce string `json:"nonce"`
	}
	if json.Unmarshal(marker, &owner) != nil || owner.Nonce != nonce {
		t.Fatal("private fixture ownership marker mismatch")
	}
	if realRequired(t, "OTTO_TELEMETRY_TEST_OTEL_RELEASE") != collectorVersion {
		t.Fatal("selected OTEL release must be", collectorVersion)
	}
	otel := realVerifiedBinary(t, "OTTO_TELEMETRY_TEST_OTEL", "OTTO_TELEMETRY_TEST_OTEL_SHA256", collectorVersion)
	clickhouse := realVerifiedBinary(t, "OTTO_TELEMETRY_TEST_CLICKHOUSE", "OTTO_TELEMETRY_TEST_CLICKHOUSE_SHA256", realRequired(t, "OTTO_TELEMETRY_TEST_CLICKHOUSE_VERSION"))
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	f := &realFixture{t: t, root: root, reportDir: reportDir, telemetryDir: filepath.Join(root, "data", "telemetry"), inspector: inspector, report: realFixtureReport{Lane: "A", Scope: "actual managed flush/OTLP/schema only; fixture gauges, not native sampling or original25 certification", Binaries: map[string]realFixtureBinary{"otel": otel, "clickhouse": clickhouse}, Phases: map[string]any{}, Cleanup: map[string]any{}}}
	t.Cleanup(f.cleanup)
	f.receipt("fixture", processidentity.PID(os.Getpid()))
	f.saveReport()
	// Only this opt-in serial fixture mutates the default client. Installer paths
	// using it cannot fetch a remote archive if staged cache validation regresses.
	previous := http.DefaultTransport
	http.DefaultTransport = realLoopbackOnly{previous}
	defer func() { http.DefaultTransport = previous }()
	realStageCollector(t, f.telemetryDir, otel)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ctx, deadline := context.WithTimeout(ctx, 7*time.Minute)
	defer deadline()
	cfg := telemetry.DefaultConfig()
	cfg.Enabled = true
	usageCfg := usage.DefaultConfig()
	usageCfg.ClickHousePath = &clickhouse.Path
	started := time.Now()
	f.engine = usage.StartEngine(ctx, usageCfg, filepath.Join(root, "data", "usage"), usage.EngineOptions{Locate: func(*string) (string, error) { return clickhouse.Path, nil }, IdleCheck: time.Hour})
	ready, cancelReady := context.WithTimeout(ctx, 30*time.Second)
	err = f.engine.WaitReady(ready)
	cancelReady()
	if err != nil {
		t.Fatal(err)
	}
	if pid := f.engine.ClickHouse().PID(); pid == nil {
		t.Fatal("real usage child PID absent")
	} else {
		f.receipt("usage", processidentity.PID(*pid))
	}
	f.phase("usage-start-seconds", time.Since(started).Seconds())
	// Production creates this file with0644 masked by runner umask077. Assert it,
	// rather than silently widening or rewriting the private configuration.
	configInfo, err := os.Stat(filepath.Join(root, "data", "usage", "clickhouse", "server", "config.xml"))
	if err != nil || configInfo.Mode().Perm() != 0600 {
		t.Fatal("private usage config mode", configInfo, err)
	}
	f.managed, err = NewManagedRuntime(nil)
	if err != nil {
		t.Fatal(err)
	}
	captured, err := f.engine.TelemetryClickHouse()
	if err != nil {
		t.Fatal(err)
	}
	f.lease, err = captured.WakeBackground(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.collector, err = f.managed.StartManaged(ctx, f.telemetryDir, f.lease.Endpoint, cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	if id := f.collector.Identity(); id == nil {
		t.Fatal("actual collector identity absent")
	} else {
		f.receipt("collector", id.PID)
	}
	validateCtx, validateCancel := context.WithTimeout(ctx, 15*time.Second)
	output, validateErr := exec.CommandContext(validateCtx, otel.Path, "validate", "--config", filepath.Join(f.telemetryDir, "collector.json")).CombinedOutput()
	validateCancel()
	f.phase("actual-config-validation", map[string]any{"output": string(output), "error": fmt.Sprint(validateErr)})
	if validateErr != nil {
		t.Fatal("actual0.163.2 config invalid", validateErr, string(output))
	}
	f.producer, err = New(f.engine, filepath.Join(root, "data"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.producer.ensureCapturedSchema(ctx, captured, f.producer.Revision(), cfg); err != nil {
		t.Fatal(err)
	}
	span := telemetry.NewSpanRecord("fixture.direct", "daemon", 250)
	span.Status = "error"
	cpu, rss := 12.5, 64.0
	point := telemetry.ResourcePoint{Timestamp: time.Now().Unix(), Process: "fixture-gauge", CPUPercent: &cpu, RSSMB: &rss}
	client, err := localClient(f.collector.Endpoints().OTLP)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	for _, signal := range []struct {
		name string
		body any
	}{{"traces", otlpTraces([]telemetry.SpanRecord{span})}, {"logs", otlpErrors([]telemetry.SpanRecord{span})}, {"metrics", otlpMetrics([]telemetry.ResourcePoint{point})}} {
		raw, _ := json.MarshalIndent(signal.body, "", "  ")
		if err = os.WriteFile(filepath.Join(reportDir, "input-"+signal.name+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err = f.producer.sendRetry(ctx, client, f.collector.Endpoints().OTLP, signal.name, signal.body); err != nil {
			t.Fatal(err)
		}
	}
	drainStart := time.Now()
	stats := f.producer.drain(ctx, f.collector, captured, f.producer.Revision(), 1)
	settled := settle(stats, 1)
	f.phase("direct-drain", map[string]any{"seconds": time.Since(drainStart).Seconds(), "stats": stats, "settled": settled})
	metricsCtx, metricsCancel := context.WithTimeout(ctx, 5*time.Second)
	request, _ := http.NewRequestWithContext(metricsCtx, "GET", f.collector.Endpoints().Metrics, nil)
	response, readErr := client.Do(request)
	if readErr == nil {
		raw, e := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024))
		response.Body.Close()
		if e == nil {
			readErr = os.WriteFile(filepath.Join(reportDir, "collector-metrics.txt"), raw, 0600)
		} else {
			readErr = e
		}
	}
	metricsCancel()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if settled.Error != nil || settled.Exported != 1 || settled.Failed != 0 {
		t.Fatal("OTLP ack is not confirmed delivery", settled)
	}
	if err = f.collector.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.collector.cleanupJoined() {
		t.Fatal("direct collector not joined")
	}
	if err = f.managed.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.managed.cleanupJoined() {
		t.Fatal("direct runtime not joined")
	}
	f.lease.Close()
	f.lease = nil
	f.collector = nil
	f.managed = nil
	queries := map[string]string{
		"traces":           "SELECT count() n FROM otto_telemetry.otel_traces WHERE TraceId='" + span.TraceID + "'",
		"logs":             "SELECT count() n FROM otto_telemetry.otel_logs WHERE TraceId='" + span.TraceID + "' AND Body='operation.error'",
		"gauge":            "SELECT count() n FROM otto_telemetry.otel_metrics_gauge WHERE Attributes['otto.process']='fixture-gauge' AND MetricName='otto.process.cpu' AND Value=12.5",
		"operation-rollup": "SELECT count() n FROM otto_telemetry.operation_minutes WHERE name='fixture.direct'",
		"resource-rollup":  "SELECT count() n FROM otto_telemetry.resource_minutes WHERE process='fixture-gauge'",
	}
	counts := map[string]float64{}
	for label, query := range queries {
		counts[label] = realCount(t, ctx, f.engine, query)
		if counts[label] <= 0 {
			t.Fatal("actual raw/rollup data absent", label, counts)
		}
	}
	f.phase("direct-actual-row-counts", counts)
	ddl, err := f.engine.QueryRows(ctx, "SELECT name,create_table_query FROM system.tables WHERE database='otto_telemetry' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	f.phase("actual-ddl", ddl)
	// A second real path goes through Start/Record/RequestFlush, source worker and
	// settlement. There is no native sampling worker; no ready assertion before
	// this explicit fixture span, and no original25-row completion claim.
	f.service, err = Start(ctx, f.engine, filepath.Join(root, "data"), cfg)
	if err != nil {
		t.Fatal(err)
	}
	buffered := telemetry.NewSpanRecord("fixture.service", "daemon", 120)
	if !f.service.TryRecord(buffered) {
		t.Fatal("actual Service rejected valid fixture span")
	}
	f.service.RequestFlush()
	realWait(t, ctx, 60*time.Second, "actual Service confirmed flush", func() bool { return f.service.Status().CollectorReady && f.service.Status().Exported >= 1 })
	if n := realCount(t, ctx, f.engine, "SELECT count() n FROM otto_telemetry.otel_traces WHERE TraceId='"+buffered.TraceID+"'"); n != 1 {
		t.Fatal("real Service trace count", n)
	}
	f.phase("actual-service-status", f.service.Status())
	if err = f.service.Configure(ctx, telemetry.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	if f.service.Status().CollectorReady {
		t.Fatal("disabled service ready")
	}
	if err = f.service.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.service.ShutdownComplete() {
		t.Fatal("Service shutdown not joined")
	}
	f.phase("total-before-cleanup-seconds", time.Since(started).Seconds())
}
