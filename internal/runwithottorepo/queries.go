package runwithottorepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

func (r *Repository) listRuns(ctx context.Context, label, query string, args ...any) ([]Run, error) {
	rows, err := r.store.Reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, repoError(label, err)
	}
	defer rows.Close()
	result := []Run{}
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			var p core.Error
			if errors.As(err, &p) {
				return nil, err
			}
			return nil, repoError(label, err)
		}
		result = append(result, run)
	}
	if err = rows.Err(); err != nil {
		return nil, repoError(label, err)
	}
	return result, nil
}
func (r *Repository) ListByWorkspace(ctx context.Context, workspace string, limit int64) ([]Run, error) {
	return r.listRuns(ctx, "list runs", "SELECT "+runColumns+" FROM otto_runs WHERE workspace_id=? ORDER BY updated_at DESC LIMIT ?", workspace, limit)
}
func (r *Repository) ListResumable(ctx context.Context) ([]Run, error) {
	return r.listRuns(ctx, "list runs by status", "SELECT "+runColumns+" FROM otto_runs WHERE status IN ('queued','resolving_source','building_context','provisioning','proving','drafting_pr')")
}
func (r *Repository) ListInterrupted(ctx context.Context) ([]Run, error) {
	return r.listRuns(ctx, "list runs by status", "SELECT "+runColumns+" FROM otto_runs WHERE status IN ('executing','reviewing')")
}
func (r *Repository) FindAwaitingForThread(ctx context.Context, workspace, chat string, thread *string) (*Run, error) {
	query := "SELECT " + runColumns + " FROM otto_runs WHERE workspace_id=? AND origin_chat=? AND status='awaiting_approval' AND "
	args := []any{workspace, chat}
	if thread == nil {
		query += "origin_thread IS NULL"
	} else {
		query += "origin_thread=?"
		args = append(args, *thread)
	}
	query += " ORDER BY updated_at DESC LIMIT 1"
	run, err := scanRun(r.store.Reader.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		var p core.Error
		if errors.As(err, &p) {
			return nil, err
		}
		return nil, repoError("find awaiting run", err)
	}
	return &run, nil
}

const eventColumns = "id,run_id,workspace_id,kind,status,message,detail_json,created_at"

func scanEvent(row scanner) (Event, error) {
	var event Event
	var raw *string
	var created string
	err := row.Scan(&event.ID, &event.RunID, &event.WorkspaceID, &event.Kind, &event.Status, &event.Message, &raw, &created)
	if err != nil {
		return event, err
	}
	if raw != nil {
		event.Detail, _ = orderedjson.Decode([]byte(*raw))
	}
	event.CreatedAt, err = parseTimestamp(created)
	return event, err
}
func (r *Repository) ListEvents(ctx context.Context, id string) ([]Event, error) {
	rows, err := r.store.Reader.QueryContext(ctx, "SELECT "+eventColumns+" FROM otto_run_events WHERE run_id=? ORDER BY created_at ASC,id ASC", id)
	if err != nil {
		return nil, repoError("list run events", err)
	}
	defer rows.Close()
	result := []Event{}
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			var p core.Error
			if errors.As(err, &p) {
				return nil, err
			}
			return nil, repoError("list run events", err)
		}
		result = append(result, event)
	}
	if err = rows.Err(); err != nil {
		return nil, repoError("list run events", err)
	}
	return result, nil
}
