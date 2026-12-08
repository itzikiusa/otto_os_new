package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"otto/internal/serdejson"
	"strings"
	"sync"
	"time"
)

// Metric is a real externally supplied sampler result. Platform sampling itself
// is a separate adapter: this store never invents successful host measurements.
type Metric struct {
	CPUPct         float64 `json:"cpu_pct"`
	MemUsedMB      float64 `json:"mem_used_mb"`
	MemTotalMB     float64 `json:"mem_total_mb"`
	MemPct         float64 `json:"mem_pct"`
	LoadAvg1       float64 `json:"load_avg_1"`
	ProcessRSSMB   float64 `json:"process_rss_mb"`
	ProcessCPUPct  float64 `json:"process_cpu_pct"`
	ActiveSessions uint32  `json:"active_sessions"`
}
type MetricPoint struct {
	TS string `json:"ts"`
	Metric
}
type metricRecord struct {
	ts     time.Time
	metric Metric
}
type metricsBuffer struct {
	mu    sync.Mutex
	rows  []metricRecord
	since *time.Time
}

func (e *Engine) StoreMetric(ctx context.Context, m Metric) error {
	if e.ClickHouse() == nil {
		return nil
	}
	e.metrics.mu.Lock()
	now := e.now()
	e.metrics.rows = append(e.metrics.rows, metricRecord{now, m})
	if len(e.metrics.rows) > 2000 {
		n := len(e.metrics.rows) - 2000
		copy(e.metrics.rows, e.metrics.rows[n:])
		e.metrics.rows = e.metrics.rows[:2000]
	}
	if e.metrics.since == nil {
		e.metrics.since = &now
	}
	due := now.Sub(*e.metrics.since) >= 300*time.Second
	e.metrics.mu.Unlock()
	if due {
		_, err := e.FlushMetrics(ctx)
		return err
	}
	return nil
}
func (e *Engine) FlushMetrics(ctx context.Context) (int, error) { return e.flushMetrics(ctx, false) }
func (e *Engine) flushMetrics(ctx context.Context, wake bool) (int, error) {
	ch := e.ClickHouse()
	if ch == nil {
		return 0, nil
	}
	if !wake && ch.Parked() {
		return 0, nil
	}
	e.metrics.mu.Lock()
	rows := e.metrics.rows
	e.metrics.rows = nil
	e.metrics.since = nil
	e.metrics.mu.Unlock()
	if len(rows) == 0 {
		return 0, nil
	}
	host, err := os.Hostname()
	if err != nil {
		host = "localhost"
	}
	var payload strings.Builder
	nullable := func(n float64) any { return json.RawMessage(serdejson.MarshalFloat64(n)) }
	for _, row := range rows {
		m := row.metric
		v := map[string]any{"ts": row.ts.UTC().Format("2006-01-02T15:04:05.000Z"), "host": host, "cpu_pct": nullable(m.CPUPct), "mem_used_mb": nullable(m.MemUsedMB), "mem_total_mb": nullable(m.MemTotalMB), "mem_pct": nullable(m.MemPct), "load_avg_1": nullable(m.LoadAvg1), "process_rss_mb": nullable(m.ProcessRSSMB), "process_cpu_pct": nullable(m.ProcessCPUPct), "active_sessions": m.ActiveSessions}
		b, err := json.Marshal(v)
		if err != nil {
			e.requeueMetrics(rows)
			return 0, err
		}
		payload.Write(b)
		payload.WriteByte('\n')
	}
	sent := true
	if wake {
		err = ch.InsertNDJSON(ctx, "system_metrics", payload.String())
	} else {
		sent, err = ch.InsertNDJSONBackground(ctx, "system_metrics", payload.String())
	}
	if err != nil || !sent {
		if err != nil && !ch.ServerAlive() {
			e.raiseHeal()
		}
		e.requeueMetrics(rows)
		return 0, err
	}
	return len(rows), nil
}
func (e *Engine) requeueMetrics(rows []metricRecord) {
	e.metrics.mu.Lock()
	defer e.metrics.mu.Unlock()
	rows = append(rows, e.metrics.rows...)
	if len(rows) > 2000 {
		rows = rows[len(rows)-2000:]
	}
	e.metrics.rows = rows
	if e.metrics.since == nil {
		now := e.now()
		e.metrics.since = &now
	}
}
func (e *Engine) SamplerWanted(liveSessions int) bool {
	now := unixNow(e.now())
	fresh := func(stamp uint64) bool {
		age := uint64(0)
		if now >= stamp {
			age = now - stamp
		}
		return age < 600
	}
	return liveSessions > 0 || fresh(e.counters.lastMetricsRead.Load()) || fresh(e.counters.lastRecord.Load())
}
func (e *Engine) notifyWake() {
	select {
	case e.woke <- struct{}{}:
	default:
	}
}
func (e *Engine) wakeLoop() {
	defer e.wg.Done()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-e.woke:
			_, _ = e.FlushMetrics(e.ctx)
		}
	}
}

// chRead mirrors source read barriers. A journal error is retained/logged by its
// owner; ordinary dashboard readers preserve source's optional-offline behavior.
func (e *Engine) chRead(ctx context.Context) *ClickHouse {
	if err := e.FlushIngestion(ctx); err != nil {
		slog.Warn("usage: pending journal rows", "error", err)
	}
	ch := e.ClickHouse()
	if ch == nil {
		return nil
	}
	e.FlushLegacy(ctx, true)
	return ch
}
func (e *Engine) Metrics(ctx context.Context, minutes uint32) ([]MetricPoint, error) {
	e.counters.lastMetricsRead.Store(unixNow(e.now()))
	if minutes < 1 {
		minutes = 1
	}
	out := []MetricPoint{}
	if ch := e.chRead(ctx); ch != nil {
		sql := fmt.Sprintf("SELECT toString(ts) AS ts, cpu_pct, mem_used_mb, mem_total_mb, mem_pct,\n                    load_avg_1, process_rss_mb, process_cpu_pct, active_sessions\n             FROM system_metrics\n             WHERE ts >= now() - INTERVAL %d MINUTE\n             ORDER BY ts", minutes)
		rows, err := ch.QueryRows(ctx, sql)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			p, err := decodeMetricPoint(row)
			if err != nil {
				return nil, internal("decode usage row: ", err)
			}
			out = append(out, p)
		}
	}
	now := e.now()
	cutoff := time.Unix(now.Unix()-int64(minutes)*60, int64(now.Nanosecond()))
	e.metrics.mu.Lock()
	defer e.metrics.mu.Unlock()
	for _, row := range e.metrics.rows {
		if !row.ts.Before(cutoff) {
			out = append(out, MetricPoint{row.ts.In(time.Local).Format("2006-01-02 15:04:05.000"), row.metric})
		}
	}
	return out, nil
}
func decodeMetricPoint(value any) (MetricPoint, error) {
	var out MetricPoint
	b, err := json.Marshal(value)
	if err != nil {
		return out, err
	}
	fields := []serdejson.Field{{Name: "ts", Kind: serdejson.String, Required: true}}
	for _, key := range []string{"cpu_pct", "mem_used_mb", "mem_total_mb", "mem_pct", "load_avg_1", "process_rss_mb", "process_cpu_pct"} {
		fields = append(fields, serdejson.Field{Name: key, Kind: serdejson.Value, Required: true, Validate: func(raw json.RawMessage) error {
			var f float64
			s := strings.TrimSpace(string(raw))
			if len(s) == 0 || s == "null" {
				return fmt.Errorf("expected f64")
			}
			return json.Unmarshal(raw, &f)
		}})
	}
	fields = append(fields, serdejson.Field{Name: "active_sessions", Kind: serdejson.Uint32, Required: true})
	selected, parseErr := serdejson.Parse(b, serdejson.Schema{Name: "MetricPoint", Fields: fields})
	if parseErr != nil {
		return out, parseErr
	}
	b, err = json.Marshal(selected)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(b, &out)
	return out, err
}

type jsonFloat float64

func (f jsonFloat) MarshalJSON() ([]byte, error) { return serdejson.MarshalFloat64(float64(f)), nil }

type metricWire struct {
	CPUPct         jsonFloat `json:"cpu_pct"`
	MemUsedMB      jsonFloat `json:"mem_used_mb"`
	MemTotalMB     jsonFloat `json:"mem_total_mb"`
	MemPct         jsonFloat `json:"mem_pct"`
	LoadAvg1       jsonFloat `json:"load_avg_1"`
	ProcessRSSMB   jsonFloat `json:"process_rss_mb"`
	ProcessCPUPct  jsonFloat `json:"process_cpu_pct"`
	ActiveSessions uint32    `json:"active_sessions"`
}

func metricToWire(m Metric) metricWire {
	return metricWire{jsonFloat(m.CPUPct), jsonFloat(m.MemUsedMB), jsonFloat(m.MemTotalMB), jsonFloat(m.MemPct), jsonFloat(m.LoadAvg1), jsonFloat(m.ProcessRSSMB), jsonFloat(m.ProcessCPUPct), m.ActiveSessions}
}
func (m Metric) MarshalJSON() ([]byte, error) { return json.Marshal(metricToWire(m)) }
func (p MetricPoint) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		TS string `json:"ts"`
		metricWire
	}{p.TS, metricToWire(p.Metric)})
}
