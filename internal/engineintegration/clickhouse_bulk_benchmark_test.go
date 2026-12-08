//go:build otto_clickhouse_interop && (darwin || linux)

package engineintegration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	"otto/internal/dbdrivers/clickhouse"
)

// These counters belong to this Go test process, including its HTTP/native
// clients and other goroutines. The ClickHouse/SQL-parser child processes,
// daemon, desktop and complete app are explicitly outside their resource scope.
type nativeBulkMeasureSample struct {
	heap  runtime.MemStats
	usage syscall.Rusage
}

func nativeBulkMeasureSampleNow(t *testing.T) nativeBulkMeasureSample {
	t.Helper()
	var sample nativeBulkMeasureSample
	runtime.ReadMemStats(&sample.heap)
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &sample.usage); err != nil {
		t.Fatalf("measure actual test process usage: %v", err)
	}
	return sample
}

func nativeBulkMeasureCPU(v syscall.Timeval) int64 {
	return int64(v.Sec)*int64(time.Second) + int64(v.Usec)*int64(time.Microsecond)
}

func nativeBulkMeasureRSS(v syscall.Rusage) uint64 {
	// Darwin reports bytes; Linux reports KiB. ru_maxrss is the process lifetime
	// high-water mark, not current RSS and not an isolated transfer peak.
	n := uint64(v.Maxrss)
	if runtime.GOOS == "linux" {
		n *= 1024
	}
	return n
}

type nativeBulkMeasurePhase struct {
	Operation          string  `json:"operation"`
	Rows               uint64  `json:"verified_protocol_rows"`
	Blocks             int     `json:"nonempty_blocks"`
	ArtifactBytes      *uint64 `json:"native_artifact_bytes"`
	ArtifactBytesScope string  `json:"native_artifact_bytes_scope"`
	Completion         string  `json:"completion"`
	WallNS             int64   `json:"client_observed_wall_ns"`
	RowsPerSecond      float64 `json:"rows_per_second"`
	ProcessUserCPUNS   int64   `json:"test_process_user_cpu_ns"`
	ProcessSystemCPUNS int64   `json:"test_process_system_cpu_ns"`
	HeapAllocBefore    uint64  `json:"go_heap_alloc_bytes_before"`
	HeapAllocAfter     uint64  `json:"go_heap_alloc_bytes_after"`
	HeapAllocPostGC    uint64  `json:"go_heap_alloc_bytes_after_explicit_gc"`
	HeapInuseBefore    uint64  `json:"go_heap_inuse_bytes_before"`
	HeapInuseAfter     uint64  `json:"go_heap_inuse_bytes_after"`
	AllocatedBytes     uint64  `json:"go_total_alloc_bytes_delta"`
	Allocations        uint64  `json:"go_mallocs_delta"`
	GCCount            uint32  `json:"go_gc_cycles_delta"`
	GCPauseNS          uint64  `json:"go_gc_pause_ns_delta"`
	RSSHighWaterBefore uint64  `json:"test_process_lifetime_max_rss_bytes_before"`
	RSSHighWaterAfter  uint64  `json:"test_process_lifetime_max_rss_bytes_after"`
}

func nativeBulkMeasureFinish(t *testing.T, operation string, result clickhouse.RawResult, blocks int, elapsed time.Duration, before nativeBulkMeasureSample) nativeBulkMeasurePhase {
	t.Helper()
	after := nativeBulkMeasureSampleNow(t)
	// This explicit retention probe is outside wall/CPU/allocation phase deltas.
	// It changes the following phase's initial state and is reported honestly.
	runtime.GC()
	var postGC runtime.MemStats
	runtime.ReadMemStats(&postGC)
	rows := uint64(0)
	if result.Rows != nil {
		rows = *result.Rows
	}
	return nativeBulkMeasurePhase{
		Operation:          operation,
		Rows:               rows,
		Blocks:             blocks,
		ArtifactBytes:      result.Bytes,
		ArtifactBytesScope: "Native API count only; null means unavailable, never inferred from heap, logical values or compressed network traffic",
		Completion:         result.Completion,
		WallNS:             elapsed.Nanoseconds(),
		RowsPerSecond:      float64(rows) / elapsed.Seconds(),
		ProcessUserCPUNS:   nativeBulkMeasureCPU(after.usage.Utime) - nativeBulkMeasureCPU(before.usage.Utime),
		ProcessSystemCPUNS: nativeBulkMeasureCPU(after.usage.Stime) - nativeBulkMeasureCPU(before.usage.Stime),
		HeapAllocBefore:    before.heap.HeapAlloc,
		HeapAllocAfter:     after.heap.HeapAlloc,
		HeapAllocPostGC:    postGC.HeapAlloc,
		HeapInuseBefore:    before.heap.HeapInuse,
		HeapInuseAfter:     after.heap.HeapInuse,
		AllocatedBytes:     after.heap.TotalAlloc - before.heap.TotalAlloc,
		Allocations:        after.heap.Mallocs - before.heap.Mallocs,
		GCCount:            after.heap.NumGC - before.heap.NumGC,
		GCPauseNS:          after.heap.PauseTotalNs - before.heap.PauseTotalNs,
		RSSHighWaterBefore: nativeBulkMeasureRSS(before.usage),
		RSSHighWaterAfter:  nativeBulkMeasureRSS(after.usage),
	}
}

func nativeBulkMeasureOracle(t *testing.T, f *interopFixture, table string) {
	t.Helper()
	qualified := tableName(f.owner.Database, table)
	unit128, unit256 := "0."+strings.Repeat("0", 17)+"1", "0."+strings.Repeat("0", 37)+"1"
	// The server computes these independently of either transfer codec. Tiny
	// decimal text, row IDs, raw timestamps, masks, dictionary relationships and
	// duplicate map entries all participate; COUNT alone cannot pass this gate.
	sql := "SELECT count(),uniqExact(n),min(n),max(n),sum(n)," +
		"toString(sum(d32)),toString(sum(amount)),toString(sum(d128)),toString(sum(d256))," +
		"countIf(toString(d32)=multiIf(n%3=0,'-0.0001',n%3=1,'0','0.0001') AND " +
		"toString(amount)=multiIf(n%3=0,'-0.000001',n%3=1,'0','0.000001') AND " +
		"toString(d128)=multiIf(n%3=0,'-" + unit128 + "',n%3=1,'0','" + unit128 + "') AND " +
		"toString(d256)=multiIf(n%3=0,'-" + unit256 + "',n%3=1,'0','" + unit256 + "'))," +
		fmt.Sprintf("countIf(toUnixTimestamp64Micro(at)=%d+toInt64(n)),", interopBulkTicks()) +
		"countIf(isNull(raw)=(n%4=0)),countIf(hex(ifNull(raw,''))='FF0001')," +
		"countIf(length(nested)=3 AND isNull(nested[1]) AND nested[2]=-0.000001 AND nested[3]=0.000001)," +
		"countIf((n%2=0 AND lc='alpha') OR (n%2=1 AND lc='β'))," +
		"countIf(length(mapKeys(ordered))=2 AND mapKeys(ordered)[1]='k' AND mapKeys(ordered)[2]='k' AND mapValues(ordered)[1]=-1 AND mapValues(ordered)[2]=9007199254740993) FROM " + qualified + " FORMAT TabSeparated"
	got := strings.TrimSuffix(string(f.post(t, sql, nil)), "\n")
	want := strings.Join([]string{"1000000", "1000000", "0", "999999", "499999500000", "-0.0001", "-0.000001", "-" + unit128, "-" + unit256, "1000000", "1000000", "1000000", "750000", "1000000", "1000000", "1000000"}, "\t")
	if got != want {
		t.Fatalf("million-row independent server values mismatch\ngot %q\nwant %q", got, want)
	}
	raw := f.post(t, "SELECT name,type FROM system.columns WHERE database='"+f.owner.Database+"' AND table='"+table+"' ORDER BY position FORMAT TabSeparatedRaw", nil)
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(interopBulkNames) {
		t.Fatalf("million-row schema: %s", raw)
	}
	for i, line := range lines {
		if strings.ReplaceAll(line, " ", "") != interopBulkNames[i]+"\t"+interopBulkTypes[i] {
			t.Fatalf("million-row schema position %d: %q", i, line)
		}
	}
}

// Run explicitly: ^TestClickHouseNativeBulkMeasurement. It is deliberately
// outside the ordinary ^TestClickHouseBulk correctness filter. This test has
// no latency/resource acceptance threshold and makes no old-app comparison.
func TestClickHouseNativeBulkMeasurement(t *testing.T) {
	f := newInterop(t)
	const table = "bulk_measurement_native_1m"
	const rows, batchRows = 1000000, 10000
	interopBulkCreate(t, f, table)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	produced, importBlocks := 0, 0
	before := nativeBulkMeasureSampleNow(t)
	started := time.Now()
	importResult, err := f.driver.NativeImportBlocks(ctx, f.config("native"), clickhouse.NativeImportRequest{Database: f.owner.Database, Table: table, QueryID: "bulk-measurement-1m-import"}, func(run context.Context) (clickhouse.NativeBlock, error) {
		if err := run.Err(); err != nil {
			return clickhouse.NativeBlock{}, err
		}
		if produced == rows {
			return clickhouse.NativeBlock{}, io.EOF
		}
		// Fixed-size batches: the callback never retains previous blocks. While
		// constructing the next batch, only it and the prior leased batch can
		// coexist at the producer boundary (at most 20k rows, not 1m rows).
		block := interopBulkBlock(produced, batchRows)
		produced += block.Rows
		importBlocks++
		return block, nil
	})
	elapsed := time.Since(started)
	if err != nil || importResult.Rows == nil || *importResult.Rows != rows || importResult.Completion != "native-end-of-stream" || produced != rows || importBlocks != 100 {
		t.Fatalf("million-row import blocks=%d produced=%d result=%+v: %v", importBlocks, produced, importResult, err)
	}
	importMeasure := nativeBulkMeasureFinish(t, "native_import", importResult, importBlocks, elapsed, before)
	nativeBulkMeasureOracle(t, f, table)
	next, exportBlocks := 0, 0
	before = nativeBulkMeasureSampleNow(t)
	started = time.Now()
	exportResult, err := f.driver.NativeExportBlocks(ctx, f.config("native"), clickhouse.NativeExportRequest{Database: f.owner.Database, Statement: "SELECT * FROM " + tableName(f.owner.Database, table) + " ORDER BY n", QueryID: "bulk-measurement-1m-export", Settings: map[string]string{"max_block_size": "10000"}}, func(_ context.Context, block clickhouse.NativeBlock) error {
		// Inspect typed vectors in place and return the lease immediately. No
		// block retention, Row(), JSON, reflection, or second wire encoding.
		if err := interopBulkInspect(block, &next); err != nil {
			return err
		}
		if block.Rows > 0 {
			exportBlocks++
		}
		return nil
	})
	elapsed = time.Since(started)
	if err != nil || exportResult.Rows == nil || *exportResult.Rows != rows || exportResult.Completion != "native-end-of-stream" || next != rows || exportBlocks < 2 {
		t.Fatalf("million-row export blocks=%d checked=%d result=%+v: %v", exportBlocks, next, exportResult, err)
	}
	exportMeasure := nativeBulkMeasureFinish(t, "native_export", exportResult, exportBlocks, elapsed, before)
	nativeBulkMeasureOracle(t, f, table)
	buildSettings := map[string]string{}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "-race", "-gcflags", "-ldflags", "-tags", "-buildmode", "-compiler", "CGO_ENABLED", "GOARCH", "GOOS":
				buildSettings[setting.Key] = setting.Value
			}
		}
	}
	report := struct {
		Kind          string                   `json:"kind"`
		Scope         string                   `json:"scope"`
		Runtime       string                   `json:"go_runtime"`
		OS            string                   `json:"os"`
		Arch          string                   `json:"arch"`
		GOMAXPROCS    int                      `json:"gomaxprocs"`
		BuildSettings map[string]string        `json:"available_build_settings"`
		Rows          int                      `json:"fixture_rows"`
		BatchRows     int                      `json:"producer_batch_rows"`
		Notes         []string                 `json:"notes"`
		Validation    string                   `json:"independent_server_validation"`
		Phases        []nativeBulkMeasurePhase `json:"phases"`
	}{
		Kind:    "otto_native_bulk_measurement_v1",
		Scope:   "Actual isolated ClickHouse Memory table and Go driver client observed end-to-end operations; resource counters cover only the Go test process",
		Runtime: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, GOMAXPROCS: runtime.GOMAXPROCS(0), BuildSettings: buildSettings, Rows: rows, BatchRows: batchRows,
		Notes: []string{
			"Not a daemon/desktop/full-app benchmark; no old implementation baseline or pass/fail performance score",
			"Available Go build settings are reported; absent settings are unknown rather than evidence of a non-race or optimized build",
			"Import includes fixture batch construction, actual native connection/setup/compression/server insertion; export includes server ORDER BY and typed per-value validation",
			"CPU deltas cover the test process and all its goroutines between snapshots, including small measurement overhead; wall time covers the operation call",
			"RSS values are process-lifetime high-water marks, not current RSS or isolated transfer peaks; Go heap snapshots are not sampled peaks",
			"Explicit post-phase GC retention probes and independent server HTTP oracles are outside timed transfer phases",
			"Each producer batch is 10k rows; exported blocks are inspected and released without retention; transport internal buffers are measured, not asserted bounded by the producer limit",
		},
		Validation: "passed COUNT/uniqExact/row-ID/decimal/tick/null/nested/LC/duplicate-map/schema checks before and after streaming export",
		Phases:     []nativeBulkMeasurePhase{importMeasure, exportMeasure},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(raw))
}
