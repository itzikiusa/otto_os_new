package usage

import (
	"context"
	"os"
	"otto/internal/transcript"
	"otto/internal/usage/pricing"
	"otto/internal/usage/reportmodel"
	"sync"
	"time"
)

type UsageStatus = reportmodel.UsageStatus
type diskState struct {
	mu    sync.Mutex
	at    time.Time
	bytes uint64
	valid bool
}

func (e *Engine) tailerStatus() *TailerStatus {
	e.reports.statusMu.Lock()
	defer e.reports.statusMu.Unlock()
	if e.reports.status == nil {
		return nil
	}
	status := *e.reports.status
	if status.Cause != nil {
		s := *status.Cause
		status.Cause = &s
	}
	return &status
}
func (e *Engine) Status(ctx context.Context) UsageStatus {
	cfg := e.Config()
	e.mu.RLock()
	ch, bin := e.ch, e.bin
	e.mu.RUnlock()
	out := UsageStatus{Enabled: cfg.Enabled, DataDir: transcript.JoinPath(e.dir, "clickhouse"), RetentionDays: cfg.RetentionDays, MetricsIntervalSecs: cfg.MetricsIntervalSecs, PricedAsOf: pricing.PricedAsOf, Tailer: e.tailerStatus()}
	if bin != "" {
		out.Binary = &bin
	}
	if ch == nil {
		return out
	}
	out.Available = true
	if version, err := ch.Version(ctx); err == nil && version != "" {
		out.Version = &version
	}
	if rows, err := ch.QueryRows(ctx, "SELECT (SELECT count() FROM usage_accounted) AS u, (SELECT count() FROM system_metrics) AS m"); err == nil && len(rows) > 0 {
		if row, ok := rows[0].(map[string]any); ok {
			out.UsageRows, _ = reportmodel.JSONU64(row["u"])
			out.MetricRows, _ = reportmodel.JSONU64(row["m"])
		}
	}
	e.metrics.mu.Lock()
	out.MetricRows += uint64(len(e.metrics.rows))
	e.metrics.mu.Unlock()
	out.DiskBytes = e.diskBytes(ctx, ch)
	return out
}
func (e *Engine) diskBytes(ctx context.Context, ch *ClickHouse) uint64 {
	e.disk.mu.Lock()
	if e.disk.valid && time.Since(e.disk.at) < 300*time.Second {
		n := e.disk.bytes
		e.disk.mu.Unlock()
		return n
	}
	e.disk.mu.Unlock()
	var n uint64
	if rows, err := ch.QueryRows(ctx, "SELECT sum(bytes_on_disk) AS n FROM system.parts"); err == nil && len(rows) > 0 {
		if row, ok := rows[0].(map[string]any); ok {
			n, _ = reportmodel.JSONU64(row["n"])
		}
	}
	if n == 0 {
		n = dirSize(ch.DataDir())
	}
	e.disk.mu.Lock()
	e.disk.at = time.Now()
	e.disk.bytes = n
	e.disk.valid = true
	e.disk.mu.Unlock()
	return n
}

// DirEntry::metadata in the source doesn't follow symbolic links. Count link
// bytes themselves, preserving ownership boundaries and avoiding directory cycles.
func dirSize(dir string) uint64 {
	file, err := os.Open(dir)
	if err != nil {
		return 0
	}
	entries, _ := file.ReadDir(-1)
	file.Close()
	var total uint64
	for _, entry := range entries {
		path := transcript.JoinPath(dir, entry.Name())
		meta, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if meta.IsDir() {
			total += dirSize(path)
		} else {
			total += uint64(meta.Size())
		}
	}
	return total
}
