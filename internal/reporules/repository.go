// Package reporules persists source review-derived workspace instruction rules.
package reporules

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/state"
)

type NewRule struct {
	Title, Body                               string
	Category, Severity, Glob, SourceFindingID *string
}
type Repository struct{ store *state.Store }

func New(store *state.Store) *Repository { return &Repository{store} }
func problem(label string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + err.Error()}
}

const columns = "id,workspace_id,title,body,category,severity,glob,source_finding_id,enabled,created_by,created_at,updated_at"

type scanner interface{ Scan(...any) error }

func scan(row scanner) (findingmodel.RepoRule, error) {
	var v findingmodel.RepoRule
	var enabled int64
	err := row.Scan(&v.ID, &v.WorkspaceID, &v.Title, &v.Body, &v.Category, &v.Severity, &v.Glob, &v.SourceFindingID, &enabled, &v.CreatedBy, &v.CreatedAt, &v.UpdatedAt)
	v.Enabled = enabled != 0
	return v, err
}
func (r *Repository) Create(ctx context.Context, workspace, by string, input NewRule) (findingmodel.RepoRule, error) {
	id, now := core.NewID(), chronotime.Now().RFC3339()
	_, err := r.store.Writer.ExecContext(ctx, `INSERT INTO repo_rules(id,workspace_id,title,body,category,severity,glob,source_finding_id,enabled,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,1,?,?,?)`, id, workspace, input.Title, input.Body, input.Category, input.Severity, input.Glob, input.SourceFindingID, by, now, now)
	if err != nil {
		return findingmodel.RepoRule{}, problem("create repo rule", err)
	}
	return r.Get(ctx, id)
}
func (r *Repository) Get(ctx context.Context, id string) (findingmodel.RepoRule, error) {
	v, err := scan(r.store.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM repo_rules WHERE id=?", id))
	if err != nil {
		return v, problem("get repo rule", err)
	}
	return v, nil
}
func (r *Repository) List(ctx context.Context, workspace string) ([]findingmodel.RepoRule, error) {
	return r.list(ctx, workspace, false)
}
func (r *Repository) ListEnabled(ctx context.Context, workspace string) ([]findingmodel.RepoRule, error) {
	return r.list(ctx, workspace, true)
}
func (r *Repository) list(ctx context.Context, workspace string, enabled bool) ([]findingmodel.RepoRule, error) {
	query := "SELECT " + columns + " FROM repo_rules WHERE workspace_id=? ORDER BY created_at DESC"
	if enabled {
		query = "SELECT " + columns + " FROM repo_rules WHERE workspace_id=? AND enabled=1 ORDER BY created_at"
	}
	rows, err := r.store.Reader.QueryContext(ctx, query, workspace)
	if err != nil {
		return nil, problem("list repo rules", err)
	}
	defer rows.Close()
	out := []findingmodel.RepoRule{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, problem("list repo rules", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (r *Repository) SetEnabled(ctx context.Context, id string, enabled bool) (findingmodel.RepoRule, error) {
	_, err := r.store.Writer.ExecContext(ctx, `UPDATE repo_rules SET enabled=?,updated_at=? WHERE id=?`, enabled, chronotime.Now().RFC3339(), id)
	if err != nil {
		return findingmodel.RepoRule{}, problem("toggle repo rule", err)
	}
	return r.Get(ctx, id)
}
func (r *Repository) Delete(ctx context.Context, id string) error {
	_, err := r.store.Writer.ExecContext(ctx, `DELETE FROM repo_rules WHERE id=?`, id)
	if err != nil {
		return problem("delete repo rule", err)
	}
	return nil
}
