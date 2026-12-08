package k8s

import (
	"context"
	"database/sql"
	"encoding/json"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type MonitorConfigRow struct {
	ClusterID     string          `json:"cluster_id"`
	Enabled       bool            `json:"enabled"`
	IntervalSecs  int64           `json:"interval_secs"`
	Namespaces    json.RawMessage `json:"namespaces"`
	Probes        json.RawMessage `json:"probes"`
	Exclusions    json.RawMessage `json:"exclusions"`
	Transport     string          `json:"transport"`
	Concurrency   int64           `json:"concurrency"`
	RetentionDays int64           `json:"retention_days"`
	SeriesCap     int64           `json:"series_cap"`
	MetricsServer bool            `json:"metrics_server"`
	RequestLabels bool            `json:"request_labels"`
	UpdatedAt     string          `json:"updated_at"`
}

func DefaultMonitorConfig(cluster string) MonitorConfigRow {
	return MonitorConfigRow{ClusterID: cluster, Enabled: false, IntervalSecs: 60, Namespaces: json.RawMessage("[]"), Probes: json.RawMessage("[]"), Exclusions: json.RawMessage("[]"), Transport: "auto", Concurrency: 8, RetentionDays: 14, SeriesCap: 1500, MetricsServer: true, RequestLabels: false, UpdatedAt: chronotime.Now().RFC3339()}
}

type MonitorStatusRow struct {
	ClusterID     string          `json:"cluster_id"`
	LastCycleAt   *string         `json:"last_cycle_at"`
	LastOKAt      *string         `json:"last_ok_at"`
	LastError     string          `json:"last_error"`
	TransportUsed string          `json:"transport_used"`
	MetricsServer string          `json:"metrics_server"`
	PodsSeen      int64           `json:"pods_seen"`
	PodsScraped   int64           `json:"pods_scraped"`
	PodsFailed    int64           `json:"pods_failed"`
	CycleMS       int64           `json:"cycle_ms"`
	Snapshot      json.RawMessage `json:"-"`
}

func EmptyMonitorStatus(cluster string) MonitorStatusRow {
	return MonitorStatusRow{ClusterID: cluster, MetricsServer: "unknown", Snapshot: json.RawMessage("{}")}
}

type SnapshotJSON struct {
	JSON        string
	LastCycleAt *string
}
type MonitorRepo struct{ store *state.Store }

func NewMonitorRepo(store *state.Store) *MonitorRepo { return &MonitorRepo{store} }
func (r *MonitorRepo) write(ctx context.Context, label, query string, args ...any) error {
	return (&ClustersRepo{r.store}).write(ctx, label, query, args...)
}
func readMap(rows *sql.Rows) (map[string]any, error) {
	columns, e := rows.Columns()
	if e != nil {
		return nil, e
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	if e = rows.Scan(dest...); e != nil {
		return nil, e
	}
	out := map[string]any{}
	for i, key := range columns {
		out[key] = values[i]
	}
	return out, nil
}
func sqlString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	}
	return ""
}
func sqlOptional(v any) *string {
	if v == nil {
		return nil
	}
	s := sqlString(v)
	return &s
}
func sqlInt(v any, fallback int64) int64 {
	if n, ok := v.(int64); ok {
		return n
	}
	return fallback
}
func jsonOr(raw string, fallback string) json.RawMessage {
	v, e := serdejson.ParseValue([]byte(raw))
	if e != nil {
		return json.RawMessage(fallback)
	}
	return v
}
func configFromMap(m map[string]any) MonitorConfigRow {
	return MonitorConfigRow{ClusterID: sqlString(m["cluster_id"]), Enabled: sqlInt(m["enabled"], 0) != 0, IntervalSecs: sqlInt(m["interval_secs"], 0), Namespaces: jsonOr(sqlString(m["namespaces_json"]), "[]"), Probes: jsonOr(sqlString(m["probes_json"]), "[]"), Exclusions: jsonOr(sqlString(m["exclusions_json"]), "[]"), Transport: sqlString(m["transport"]), Concurrency: sqlInt(m["concurrency"], 0), RetentionDays: sqlInt(m["retention_days"], 0), SeriesCap: sqlInt(m["series_cap"], 1500), MetricsServer: sqlInt(m["metrics_server"], 1) != 0, RequestLabels: sqlInt(m["request_labels"], 0) != 0, UpdatedAt: sqlString(m["updated_at"])}
}
func statusFromMap(m map[string]any) MonitorStatusRow {
	return MonitorStatusRow{ClusterID: sqlString(m["cluster_id"]), LastCycleAt: sqlOptional(m["last_cycle_at"]), LastOKAt: sqlOptional(m["last_ok_at"]), LastError: sqlString(m["last_error"]), TransportUsed: sqlString(m["transport_used"]), MetricsServer: sqlString(m["metrics_server"]), PodsSeen: sqlInt(m["pods_seen"], 0), PodsScraped: sqlInt(m["pods_scraped"], 0), PodsFailed: sqlInt(m["pods_failed"], 0), CycleMS: sqlInt(m["cycle_ms"], 0), Snapshot: jsonOr(sqlString(m["snapshot_json"]), "{}")}
}
func (r *MonitorRepo) optional(ctx context.Context, label, query string, args ...any) (map[string]any, error) {
	rows, e := r.store.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, dbError(label, rows.Err())
	}
	m, e := readMap(rows)
	return m, dbError(label, e)
}
func (r *MonitorRepo) GetConfig(ctx context.Context, id string) (*MonitorConfigRow, error) {
	m, e := r.optional(ctx, "k8s monitor config", "SELECT * FROM k8s_monitor_configs WHERE cluster_id=?", id)
	if e != nil || m == nil {
		return nil, e
	}
	c := configFromMap(m)
	return &c, nil
}
func rawJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	return string(raw)
}
func (r *MonitorRepo) UpsertConfig(ctx context.Context, row MonitorConfigRow) (MonitorConfigRow, error) {
	e := r.write(ctx, "upsert k8s monitor config", `INSERT INTO k8s_monitor_configs(cluster_id,enabled,interval_secs,namespaces_json,probes_json,exclusions_json,transport,concurrency,retention_days,series_cap,metrics_server,request_labels,updated_at)VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(cluster_id) DO UPDATE SET enabled=excluded.enabled,interval_secs=excluded.interval_secs,namespaces_json=excluded.namespaces_json,probes_json=excluded.probes_json,exclusions_json=excluded.exclusions_json,transport=excluded.transport,concurrency=excluded.concurrency,retention_days=excluded.retention_days,series_cap=excluded.series_cap,metrics_server=excluded.metrics_server,request_labels=excluded.request_labels,updated_at=excluded.updated_at`, row.ClusterID, row.Enabled, row.IntervalSecs, rawJSON(row.Namespaces), rawJSON(row.Probes), rawJSON(row.Exclusions), row.Transport, row.Concurrency, row.RetentionDays, row.SeriesCap, row.MetricsServer, row.RequestLabels, chronotime.Now().RFC3339())
	if e != nil {
		return MonitorConfigRow{}, e
	}
	saved, e := r.GetConfig(ctx, row.ClusterID)
	if e != nil {
		return MonitorConfigRow{}, e
	}
	if saved == nil {
		return MonitorConfigRow{}, core.Error{Kind: core.NotFound, Detail: "k8s monitor config"}
	}
	return *saved, nil
}
func (r *MonitorRepo) ListEnabled(ctx context.Context) ([]MonitorConfigRow, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT * FROM k8s_monitor_configs WHERE enabled=1 ORDER BY cluster_id")
	if e != nil {
		return nil, dbError("list k8s monitor configs", e)
	}
	defer rows.Close()
	out := []MonitorConfigRow{}
	for rows.Next() {
		m, e := readMap(rows)
		if e != nil {
			return nil, dbError("list k8s monitor configs", e)
		}
		out = append(out, configFromMap(m))
	}
	return out, dbError("list k8s monitor configs", rows.Err())
}
func (r *MonitorRepo) GetStatus(ctx context.Context, id string) (*MonitorStatusRow, error) {
	m, e := r.optional(ctx, "k8s monitor status", "SELECT * FROM k8s_monitor_status WHERE cluster_id=?", id)
	if e != nil || m == nil {
		return nil, e
	}
	s := statusFromMap(m)
	return &s, nil
}
func (r *MonitorRepo) GetStatusMeta(ctx context.Context, id string) (*MonitorStatusRow, error) {
	m, e := r.optional(ctx, "k8s monitor status", `SELECT cluster_id,last_cycle_at,last_ok_at,last_error,transport_used,metrics_server,pods_seen,pods_scraped,pods_failed,cycle_ms,'null' AS snapshot_json FROM k8s_monitor_status WHERE cluster_id=?`, id)
	if e != nil || m == nil {
		return nil, e
	}
	s := statusFromMap(m)
	s.Snapshot = json.RawMessage("null")
	return &s, nil
}
func (r *MonitorRepo) GetSnapshotJSON(ctx context.Context, id string) (*SnapshotJSON, error) {
	m, e := r.optional(ctx, "k8s monitor snapshot", "SELECT snapshot_json,last_cycle_at FROM k8s_monitor_status WHERE cluster_id=?", id)
	if e != nil || m == nil {
		return nil, e
	}
	return &SnapshotJSON{sqlString(m["snapshot_json"]), sqlOptional(m["last_cycle_at"])}, nil
}
func (r *MonitorRepo) UpsertStatusWithSnapshotString(ctx context.Context, row MonitorStatusRow, snapshot string) error {
	return r.write(ctx, "upsert k8s monitor status", `INSERT INTO k8s_monitor_status(cluster_id,last_cycle_at,last_ok_at,last_error,transport_used,metrics_server,pods_seen,pods_scraped,pods_failed,cycle_ms,snapshot_json)VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(cluster_id) DO UPDATE SET last_cycle_at=excluded.last_cycle_at,last_ok_at=excluded.last_ok_at,last_error=excluded.last_error,transport_used=excluded.transport_used,metrics_server=excluded.metrics_server,pods_seen=excluded.pods_seen,pods_scraped=excluded.pods_scraped,pods_failed=excluded.pods_failed,cycle_ms=excluded.cycle_ms,snapshot_json=excluded.snapshot_json`, row.ClusterID, row.LastCycleAt, row.LastOKAt, row.LastError, row.TransportUsed, row.MetricsServer, row.PodsSeen, row.PodsScraped, row.PodsFailed, row.CycleMS, snapshot)
}
func (r *MonitorRepo) UpsertStatus(ctx context.Context, row MonitorStatusRow) error {
	return r.UpsertStatusWithSnapshotString(ctx, row, rawJSON(row.Snapshot))
}
func (r *MonitorRepo) UpsertStatusKeepSnapshot(ctx context.Context, row MonitorStatusRow) error {
	var changed int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, `UPDATE k8s_monitor_status SET last_cycle_at=?,last_ok_at=?,last_error=?,transport_used=?,metrics_server=?,pods_seen=?,pods_scraped=?,pods_failed=?,cycle_ms=? WHERE cluster_id=?`, row.LastCycleAt, row.LastOKAt, row.LastError, row.TransportUsed, row.MetricsServer, row.PodsSeen, row.PodsScraped, row.PodsFailed, row.CycleMS, row.ClusterID)
		if e != nil {
			return dbError("update k8s monitor status", e)
		}
		changed, e = result.RowsAffected()
		return dbError("update k8s monitor status", e)
	})
	if e != nil {
		return e
	}
	if changed == 0 {
		return r.UpsertStatus(ctx, row)
	}
	return nil
}
func (r *MonitorRepo) Delete(ctx context.Context, id string) error {
	if e := r.write(ctx, "delete k8s monitor config", "DELETE FROM k8s_monitor_configs WHERE cluster_id=?", id); e != nil {
		return e
	}
	return r.write(ctx, "delete k8s monitor status", "DELETE FROM k8s_monitor_status WHERE cluster_id=?", id)
}
