package gomemdiag

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeQuery struct {
	sql   string
	wake  bool
	ran   bool
	rows  []any
	err   error
	calls int
}

func (f *fakeQuery) QueryRowsBackground(_ context.Context, q string, w bool) ([]any, bool, error) {
	f.calls++
	f.sql = q
	f.wake = w
	return f.rows, f.ran, f.err
}
func TestCHReadUsesOnlyFixedReadOnlyBackgroundQueryWithoutWake(t *testing.T) {
	f := &fakeQuery{ran: true, rows: []any{map[string]any{"metric": "async.jemalloc.allocated", "value": json.Number("1048576")}, map[string]any{"metric": "current.MemoryTracking", "value": json.Number("2048")}}}
	got := ReadClickHouse(context.Background(), f)
	if got.Status != "sampled" || len(got.Metrics) != 2 || got.Metrics[0].Value != 1048576 || f.wake || f.calls != 1 || f.sql != MemoryMetricsSQL {
		t.Fatalf("wrong source path %#v %#v", got, f)
	}
	upper := strings.ToUpper(f.sql)
	for _, bad := range []string{"SYSTEM ", "INSERT ", "ALTER ", "QUERY_LOG", "PROCESSES"} {
		if strings.Contains(upper, bad) {
			t.Fatal("non-numeric/read-only source", bad)
		}
	}
	if !strings.Contains(f.sql, "system.asynchronous_metrics") || !strings.Contains(f.sql, "system.metrics") || !strings.Contains(f.sql, "LIMIT 32") {
		t.Fatal("unbounded or wrong source query")
	}
}
func TestCHParkedUnavailableAndErrorsAreNotZeroMetrics(t *testing.T) {
	for _, f := range []*fakeQuery{{ran: false}, {ran: true, err: context.DeadlineExceeded}, {ran: true, err: errors.New("synthetic secret must never be serialized")}, {ran: true, rows: []any{map[string]any{"metric": "user.secret", "value": json.Number("1")}}}} {
		got := ReadClickHouse(context.Background(), f)
		if got.Status == "sampled" || len(got.Metrics) != 0 {
			t.Fatalf("unavailable became numeric zeros %#v", got)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), "secret") {
			t.Fatal("raw failure/value leaked")
		}
	}
}
