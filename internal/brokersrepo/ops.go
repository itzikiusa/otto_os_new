package brokersrepo

import (
	"context"
	"errors"
	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type LagAlertRow struct {
	ID, ClusterID, Topic, GroupName string
	Threshold                       int64
	Enabled                         bool
	CreatedAt                       chronotime.Time
}
type NewLagAlert struct {
	ClusterID, Topic, GroupName string
	Threshold                   int64
}
type ReplayRow struct {
	ID, ClusterID, SourceTopic, TargetTopic string
	Count                                   int64
	EvidenceJSON, Status                    string
	CreatedAt                               chronotime.Time
}
type OpsRepo struct{ pool *state.Store }
type BrokerOpsRepo = OpsRepo

func NewOps(s *state.Store) *OpsRepo { return &OpsRepo{pool: s} }

const alertColumns = "id, cluster_id, topic, group_name, threshold, enabled, created_at"
const replayColumns = "id, cluster_id, source_topic, target_topic, count, evidence_json, status, created_at"

func readAlert(s scanner, label string) (LagAlertRow, error) {
	var a LagAlertRow
	var enabled int64
	var ts string
	if e := s.Scan(&a.ID, &a.ClusterID, &a.Topic, &a.GroupName, &a.Threshold, &enabled, &ts); e != nil {
		return a, dbError(label, e)
	}
	a.Enabled = enabled != 0
	var e error
	a.CreatedAt, e = timestamp(ts)
	return a, e
}
func readReplay(s scanner, label string) (ReplayRow, error) {
	var a ReplayRow
	var ts string
	if e := s.Scan(&a.ID, &a.ClusterID, &a.SourceTopic, &a.TargetTopic, &a.Count, &a.EvidenceJSON, &a.Status, &ts); e != nil {
		return a, dbError(label, e)
	}
	var e error
	a.CreatedAt, e = timestamp(ts)
	return a, e
}
func (r *OpsRepo) ListAlerts(ctx context.Context, cluster string) ([]LagAlertRow, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+alertColumns+" FROM broker_lag_alerts WHERE cluster_id = ? ORDER BY topic, group_name", cluster)
	if e != nil {
		return nil, dbError("list lag alerts", e)
	}
	defer rows.Close()
	out := make([]LagAlertRow, 0)
	for rows.Next() {
		a, e := readAlert(rows, "list lag alerts")
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list lag alerts", e)
	}
	return out, nil
}
func (r *OpsRepo) CreateAlert(ctx context.Context, a NewLagAlert) (LagAlertRow, error) {
	id := core.NewID()
	_, e := r.pool.Writer.ExecContext(ctx, "INSERT INTO broker_lag_alerts (id, cluster_id, topic, group_name, threshold, enabled, created_at) VALUES (?, ?, ?, ?, ?, 1, ?)", id, a.ClusterID, a.Topic, a.GroupName, a.Threshold, chronotime.Now().RFC3339())
	if e != nil {
		var se sqlite3.Error
		if errors.As(e, &se) && (se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
			return LagAlertRow{}, core.Error{Kind: core.Conflict, Detail: "a lag alert for this cluster/topic/group already exists"}
		}
		return LagAlertRow{}, dbError("create lag alert", e)
	}
	return r.GetAlert(ctx, id)
}
func (r *OpsRepo) GetAlert(ctx context.Context, id string) (LagAlertRow, error) {
	return readAlert(r.pool.Reader.QueryRowContext(ctx, "SELECT "+alertColumns+" FROM broker_lag_alerts WHERE id = ?", id), "lag alert")
}
func (r *OpsRepo) deleteAlert(ctx context.Context, id, query string, args ...any) error {
	result, e := r.pool.Writer.ExecContext(ctx, query, args...)
	if e != nil {
		return dbError("delete lag alert", e)
	}
	n, e := result.RowsAffected()
	if e != nil {
		return dbError("delete lag alert", e)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "lag alert " + id}
	}
	return nil
}
func (r *OpsRepo) DeleteAlert(ctx context.Context, id string) error {
	return r.deleteAlert(ctx, id, "DELETE FROM broker_lag_alerts WHERE id = ?", id)
}

// DeleteAlertForCluster is the explicitly approved authorization correction.
// Combining scope and identity in the DELETE prevents a check/delete race.
func (r *OpsRepo) DeleteAlertForCluster(ctx context.Context, cluster, id string) error {
	return r.deleteAlert(ctx, id, "DELETE FROM broker_lag_alerts WHERE id = ? AND cluster_id = ?", id, cluster)
}
func (r *OpsRepo) RecordReplay(ctx context.Context, cluster, source, target string, count int64, evidence any) (ReplayRow, error) {
	text, e := jsonText(evidence)
	if e != nil {
		return ReplayRow{}, e
	}
	id := core.NewID()
	_, e = r.pool.Writer.ExecContext(ctx, "INSERT INTO broker_replays (id, cluster_id, source_topic, target_topic, count, evidence_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)", id, cluster, source, target, count, text, chronotime.Now().RFC3339())
	if e != nil {
		return ReplayRow{}, dbError("record replay", e)
	}
	return r.GetReplay(ctx, id)
}
func (r *OpsRepo) StartReplay(ctx context.Context, cluster, source, target string) (ReplayRow, error) {
	id := core.NewID()
	_, e := r.pool.Writer.ExecContext(ctx, "INSERT INTO broker_replays (id, cluster_id, source_topic, target_topic, count, evidence_json, status, created_at) VALUES (?, ?, ?, ?, 0, '[]', 'running', ?)", id, cluster, source, target, chronotime.Now().RFC3339())
	if e != nil {
		return ReplayRow{}, dbError("start replay", e)
	}
	return r.GetReplay(ctx, id)
}
func (r *OpsRepo) UpdateReplay(ctx context.Context, id string, count int64, evidence any, status string) error {
	text, e := jsonText(evidence)
	if e != nil {
		return e
	}
	result, e := r.pool.Writer.ExecContext(ctx, "UPDATE broker_replays SET count = ?, evidence_json = ?, status = ? WHERE id = ?", count, text, status, id)
	if e != nil {
		return dbError("update replay", e)
	}
	n, e := result.RowsAffected()
	if e != nil {
		return dbError("update replay", e)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "replay " + id}
	}
	return nil
}
func (r *OpsRepo) MarkInterruptedReplays(ctx context.Context, before chronotime.Time) (uint64, error) {
	result, e := r.pool.Writer.ExecContext(ctx, "UPDATE broker_replays SET status = 'interrupted' WHERE status = 'running' AND created_at < ?", before.RFC3339())
	if e != nil {
		return 0, dbError("mark interrupted replays", e)
	}
	n, e := result.RowsAffected()
	return uint64(n), dbError("mark interrupted replays", e)
}
func (r *OpsRepo) GetReplay(ctx context.Context, id string) (ReplayRow, error) {
	return readReplay(r.pool.Reader.QueryRowContext(ctx, "SELECT "+replayColumns+" FROM broker_replays WHERE id = ?", id), "replay")
}
func (r *OpsRepo) RecentReplays(ctx context.Context, cluster string, limit int64) ([]ReplayRow, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+replayColumns+" FROM broker_replays WHERE cluster_id = ? ORDER BY created_at DESC LIMIT ?", cluster, limit)
	if e != nil {
		return nil, dbError("recent replays", e)
	}
	defer rows.Close()
	out := make([]ReplayRow, 0)
	for rows.Next() {
		a, e := readReplay(rows, "recent replays")
		if e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("recent replays", e)
	}
	return out, nil
}
