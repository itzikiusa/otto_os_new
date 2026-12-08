// Package activityrepo owns the source agent trail and normalized task tracker.
// Authorization belongs to callers; the owner-scoped summary query is provided
// explicitly so non-admin APIs need not load another user's activity.
package activityrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/activitymodel"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"otto/internal/state"
	"slices"
)

type Repo struct{ store *state.Store }

func New(store *state.Store) *Repo { return &Repo{store} }

type NewTrail struct {
	SessionID, WorkspaceID string
	Source                 activitymodel.TrailSource
	Kind                   activitymodel.TrailKind
	Level                  activitymodel.TrailLevel
	Summary                string
	Detail                 *json.RawMessage
}
type NewTask struct {
	ExtID  *string
	Title  string
	Status activitymodel.TaskStatus
}
type PendingNudge struct {
	TaskID, SessionID, WorkspaceID, Title string
	Description                           *string
	CreatedAt                             chronotime.Time
}

func dbError(label string, e error) error {
	if e == nil {
		return nil
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func internal(detail string) error { return core.Error{Kind: core.Internal, Detail: detail} }
func timestamp(s string) (chronotime.Time, error) {
	t, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return t, internal(fmt.Sprintf("bad timestamp '%s': %v", s, e))
	}
	return t, nil
}
func (r *Repo) write(ctx context.Context, label, q string, args ...any) error {
	return dbError(label, r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, q, args...); return e }))
}

const trailColumns = "id,session_id,workspace_id,ts,source,kind,level,summary,detail_json"
const taskColumns = "id,session_id,workspace_id,ext_id,title,status,position,created_at,updated_at,source,description,nudge_pending,nudged_at"

type scanner interface{ Scan(...any) error }

func scanTrail(s scanner) (activitymodel.TrailEvent, error) {
	var row activitymodel.TrailEvent
	var ts, source, kind, level string
	var detail sql.NullString
	if e := s.Scan(&row.ID, &row.SessionID, &row.WorkspaceID, &ts, &source, &kind, &level, &row.Summary, &detail); e != nil {
		return row, e
	}
	var e error
	row.TS, e = timestamp(ts)
	if e != nil {
		return row, e
	}
	var ok bool
	row.Source, ok = activitymodel.ParseTrailSource(source)
	if !ok {
		return row, internal("bad trail source")
	}
	row.Kind, ok = activitymodel.ParseTrailKind(kind)
	if !ok {
		return row, internal("bad trail kind")
	}
	row.Level, ok = activitymodel.ParseTrailLevel(level)
	if !ok {
		row.Level = activitymodel.TrailLevelInfo
	}
	if detail.Valid {
		raw, e := serdejson.ParseValue([]byte(detail.String))
		if e != nil {
			return row, internal("bad trail detail: " + e.Error())
		}
		// Stored JSON is a fresh source serde_json::Value boundary. Parse once;
		// write the resulting projection without normalizing its floats again.
		value, decodeErr := orderedjson.Decode(raw)
		if decodeErr != nil {
			return row, internal("bad trail detail: " + decodeErr.Error())
		}
		encoded, encodeErr := orderedjson.Marshal(value)
		if encodeErr != nil {
			return row, internal("bad trail detail: " + encodeErr.Error())
		}
		materialized := json.RawMessage(encoded)
		row.Detail = &materialized
	}
	return row, nil
}
func scanTask(s scanner) (activitymodel.AgentTask, error) {
	var row activitymodel.AgentTask
	var ext, description, nudged sql.NullString
	var created, updated, status string
	var pending int64
	if e := s.Scan(&row.ID, &row.SessionID, &row.WorkspaceID, &ext, &row.Title, &status, &row.Position, &created, &updated, &row.Source, &description, &pending, &nudged); e != nil {
		return row, e
	}
	var ok bool
	row.Status, ok = activitymodel.ParseTaskStatus(status)
	if !ok {
		return row, internal("bad task status")
	}
	var e error
	row.CreatedAt, e = timestamp(created)
	if e != nil {
		return row, e
	}
	row.UpdatedAt, e = timestamp(updated)
	if e != nil {
		return row, e
	}
	if ext.Valid {
		row.ExtID = &ext.String
	}
	if description.Valid {
		row.Description = &description.String
	}
	row.NudgePending = pending != 0
	if nudged.Valid {
		t, e := timestamp(nudged.String)
		if e != nil {
			return row, e
		}
		row.NudgedAt = &t
	}
	return row, nil
}
func (r *Repo) AppendTrail(ctx context.Context, in NewTrail) (activitymodel.TrailEvent, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	var detail any
	if in.Detail != nil {
		raw, e := serdejson.ParseValue(*in.Detail)
		if e != nil {
			return activitymodel.TrailEvent{}, internal("encode trail detail: " + e.Error())
		}
		detail = string(raw)
	}
	e := r.write(ctx, "append trail", "INSERT INTO agent_trail(id,session_id,workspace_id,ts,source,kind,level,summary,detail_json) VALUES(?,?,?,?,?,?,?,?,?)", id, in.SessionID, in.WorkspaceID, now, in.Source, in.Kind, in.Level, in.Summary, detail)
	if e != nil {
		return activitymodel.TrailEvent{}, e
	}
	return r.GetTrail(ctx, id)
}
func (r *Repo) GetTrail(ctx context.Context, id string) (activitymodel.TrailEvent, error) {
	row, e := scanTrail(r.store.Reader.QueryRowContext(ctx, "SELECT "+trailColumns+" FROM agent_trail WHERE id=?", id))
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) {
			return row, e
		}
		return row, dbError("trail entry", e)
	}
	return row, nil
}
func (r *Repo) ListTrail(ctx context.Context, id string, limit int64) ([]activitymodel.TrailEvent, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+trailColumns+" FROM agent_trail WHERE session_id=? ORDER BY ts DESC,id DESC LIMIT ?", id, limit)
	if e != nil {
		return nil, dbError("trail", e)
	}
	defer rows.Close()
	out := []activitymodel.TrailEvent{}
	for rows.Next() {
		row, e := scanTrail(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, row)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("trail", e)
	}
	slices.Reverse(out)
	return out, nil
}
func (r *Repo) ListTasks(ctx context.Context, id string) ([]activitymodel.AgentTask, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+taskColumns+" FROM agent_tasks WHERE session_id=? ORDER BY position ASC,id ASC", id)
	if e != nil {
		return nil, dbError("tasks", e)
	}
	defer rows.Close()
	out := []activitymodel.AgentTask{}
	for rows.Next() {
		row, e := scanTask(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, row)
	}
	return out, dbError("tasks", rows.Err())
}
