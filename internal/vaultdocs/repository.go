package vaultdocs

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
)

type RunRow struct {
	ID                                                                        string
	VaultID                                                                   int64
	WorkspaceID, Kind, State, Prompt, TargetDir, NotePath, Payload, StartedAt string
	FinishedAt                                                                *string
	UpdatedAt                                                                 string
}
type Repository struct{ store *state.Store }

func NewRepository(s *state.Store) *Repository      { return &Repository{store: s} }
func (r *Repository) UsesStore(s *state.Store) bool { return r != nil && s != nil && r.store == s }
func dbError(label string, e error) error {
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func (r *Repository) Upsert(ctx context.Context, v RunRow) error {
	return r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO vault_docs_runs (id,vault_id,ws_id,kind,state,prompt,target_dir,note_path,payload,started_at,finished_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET state=excluded.state,payload=excluded.payload,finished_at=excluded.finished_at,updated_at=excluded.updated_at`, v.ID, v.VaultID, v.WorkspaceID, v.Kind, v.State, v.Prompt, v.TargetDir, v.NotePath, v.Payload, v.StartedAt, v.FinishedAt, chronotime.Now().RFC3339())
		if e != nil {
			return dbError("upsert vault docs run", e)
		}
		return nil
	})
}

type scanner interface{ Scan(...any) error }

const rowColumns = "id,vault_id,ws_id,kind,state,prompt,target_dir,note_path,payload,started_at,finished_at,updated_at"

func scanRow(s scanner) (RunRow, error) {
	var v RunRow
	e := s.Scan(&v.ID, &v.VaultID, &v.WorkspaceID, &v.Kind, &v.State, &v.Prompt, &v.TargetDir, &v.NotePath, &v.Payload, &v.StartedAt, &v.FinishedAt, &v.UpdatedAt)
	return v, e
}
func (r *Repository) one(ctx context.Context, label, q string, args ...any) (*RunRow, error) {
	v, e := scanRow(r.store.Reader.QueryRowContext(ctx, q, args...))
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError(label, e)
	}
	return &v, nil
}
func (r *Repository) Get(ctx context.Context, id string) (*RunRow, error) {
	return r.one(ctx, "get vault docs run", "SELECT "+rowColumns+" FROM vault_docs_runs WHERE id=?", id)
}
func (r *Repository) many(ctx context.Context, label, q string, args ...any) ([]RunRow, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []RunRow{}
	for rows.Next() {
		v, e := scanRow(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	return out, nil
}
func (r *Repository) ListForVault(ctx context.Context, ws string, id, limit int64) ([]RunRow, error) {
	return r.many(ctx, "list vault docs runs", "SELECT "+rowColumns+" FROM vault_docs_runs WHERE vault_id=? AND ws_id=? ORDER BY started_at DESC,id DESC LIMIT ?", id, ws, limit)
}
func (r *Repository) LatestRefineForNote(ctx context.Context, id int64, path string) (*RunRow, error) {
	return r.one(ctx, "latest refine for note", "SELECT "+rowColumns+" FROM vault_docs_runs WHERE vault_id=? AND kind='refine' AND note_path=? ORDER BY started_at DESC,id DESC LIMIT 1", id, path)
}
func (r *Repository) LatestRefineForNoteScoped(ctx context.Context, id int64, path, ws, creator string) (*RunRow, error) {
	return r.one(ctx, "latest scoped refine for note", `SELECT r.id,r.vault_id,r.ws_id,r.kind,r.state,r.prompt,r.target_dir,r.note_path,r.payload,r.started_at,r.finished_at,r.updated_at FROM vault_docs_runs r JOIN sessions s ON s.id=CASE WHEN json_valid(r.payload) THEN json_extract(r.payload,'$.agents[0].session_id') END WHERE r.vault_id=? AND r.kind='refine' AND r.note_path=? AND r.ws_id=? AND s.workspace_id=? AND s.created_by=? ORDER BY r.started_at DESC,r.id DESC LIMIT 1`, id, path, ws, ws, creator)
}
func (r *Repository) Delete(ctx context.Context, id string) (bool, error) {
	var found bool
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		v, e := tx.ExecContext(ctx, "DELETE FROM vault_docs_runs WHERE id=?", id)
		if e != nil {
			return dbError("delete vault docs run", e)
		}
		n, e := v.RowsAffected()
		if e != nil {
			return dbError("delete vault docs run", e)
		}
		found = n > 0
		return nil
	})
	return found, e
}
func (r *Repository) ListUnfinished(ctx context.Context) ([]RunRow, error) {
	return r.many(ctx, "list unfinished vault docs runs", "SELECT "+rowColumns+" FROM vault_docs_runs WHERE state IN ('running','summarizing','reviewing','revising')")
}
func RowToRun(row RunRow) (Run, error) {
	var v Run
	e := v.UnmarshalJSON([]byte(row.Payload))
	if e != nil {
		return v, e
	}
	v.State = row.State
	return v, nil
}
func RunToRow(v Run) RunRow {
	payload, e := orderedjson.Marshal(v)
	if e != nil {
		payload = []byte("{}")
	}
	return RunRow{ID: v.ID, VaultID: v.VaultID, WorkspaceID: v.WorkspaceID, Kind: v.Kind, State: v.State, Prompt: v.Prompt, TargetDir: v.TargetDir, NotePath: v.NotePath, Payload: string(payload), StartedAt: v.StartedAt, FinishedAt: v.FinishedAt}
}
