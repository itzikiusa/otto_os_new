package telemetrycollector

import (
	"otto/internal/telemetry"
	"strings"
	"testing"
)

func TestSourceSlowQueryFiltersBeforeLimiting(t *testing.T) {
	sql := slowOperationsSQL(telemetry.DefaultConfig())
	a, b := strings.Index(sql, "HAVING count >= 3 AND p95_ms >= 100"), strings.Index(sql, "LIMIT 500")
	if a < 0 || a >= b {
		t.Fatal(sql)
	}
	if strings.Contains(sql, "LIMIT 1000") {
		t.Fatal(sql)
	}
}
func TestSourceTraceDrilldownIsBoundedByTraceIDLookup(t *testing.T) {
	sql := traceSQL("0123456789abcdef0123456789abcdef", 1)
	if !strings.Contains(sql, "FROM otto_telemetry.otel_traces_trace_id_ts WHERE TraceId=") {
		t.Fatal(sql)
	}
	if !strings.Contains(sql, "Timestamp>=(SELECT min(Start)") {
		t.Fatal(sql)
	}
	if !strings.Contains(sql, "Timestamp<=(SELECT max(End)+1") {
		t.Fatal(sql)
	}
}
func TestSchemaQueriesRetainOwnedTablesCapsAndTTL(t *testing.T) {
	c := telemetry.DefaultConfig()
	sql := schemaStatements(c)
	if len(sql) != 17 {
		t.Fatal(len(sql))
	}
	for _, s := range sql {
		if !strings.Contains(s, "otto_telemetry.") {
			t.Fatal(s)
		}
	}
	if !strings.Contains(resourcesSQL(720), "INTERVAL 30 MINUTE") || !strings.Contains(resourcesSQL(1), "INTERVAL 1 MINUTE") {
		t.Fatal("bucket cap")
	}
	if !strings.Contains(selfTimesSQL(c), "LIMIT 10000 SETTINGS max_execution_time=10,max_memory_usage=268435456,join_use_nulls=0") {
		t.Fatal("lost budget")
	}
}
