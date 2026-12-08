package mission

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
)

type SavedView struct {
	ID          string          `json:"id"`
	UserID      string          `json:"user_id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	Filter      any             `json:"filter"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

func (v SavedView) MarshalJSON() ([]byte, error) {
	o := orderedjson.New()
	o.Set("id", v.ID)
	o.Set("user_id", v.UserID)
	o.Set("workspace_id", v.WorkspaceID)
	o.Set("name", v.Name)
	o.Set("filter", v.Filter)
	o.Set("created_at", v.CreatedAt)
	return orderedjson.Marshal(o)
}
func dbError(label string, e error) error {
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func scanSaved(row interface{ Scan(...any) error }) (SavedView, error) {
	var v SavedView
	var filter, created string
	e := row.Scan(&v.ID, &v.UserID, &v.WorkspaceID, &v.Name, &filter, &created)
	if e != nil {
		return v, e
	}
	v.Filter, e = orderedjson.Decode([]byte(filter))
	if e != nil {
		v.Filter = orderedjson.New()
	}
	v.CreatedAt, e = chronotime.ParseRFC3339Detailed(created)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", created, e)}
	}
	return v, nil
}
func (s *Service) ListSaved(ctx context.Context, ws, user string) ([]SavedView, error) {
	rows, e := s.store.Reader.QueryContext(ctx, `SELECT id,user_id,workspace_id,name,filter_json,created_at FROM saved_views WHERE workspace_id=? AND user_id=? ORDER BY created_at DESC`, ws, user)
	if e != nil {
		return nil, dbError("list saved views", e)
	}
	defer rows.Close()
	out := []SavedView{}
	for rows.Next() {
		v, e := scanSaved(rows)
		if e != nil {
			var ce core.Error
			if errors.As(e, &ce) {
				return nil, e
			}
			return nil, dbError("list saved views", e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list saved views", e)
	}
	return out, nil
}
func (s *Service) GetSaved(ctx context.Context, id string) (SavedView, error) {
	v, e := scanSaved(s.store.Reader.QueryRowContext(ctx, `SELECT id,user_id,workspace_id,name,filter_json,created_at FROM saved_views WHERE id=?`, id))
	if e != nil {
		var ce core.Error
		if errors.As(e, &ce) {
			return v, e
		}
		return v, dbError("get saved view", e)
	}
	return v, nil
}
func (s *Service) CreateSaved(ctx context.Context, ws, user, name string, filter any) (SavedView, error) {
	id := core.NewID()
	raw, e := orderedjson.Marshal(filter)
	if e != nil {
		return SavedView{}, core.Error{Kind: core.Internal, Detail: "serialize filter: " + e.Error()}
	}
	_, e = s.store.Writer.ExecContext(ctx, `INSERT INTO saved_views(id,user_id,workspace_id,name,filter_json,created_at)VALUES(?,?,?,?,?,?)`, id, user, ws, name, string(raw), chronotime.Now().RFC3339())
	if e != nil {
		return SavedView{}, dbError("create saved view", e)
	}
	return s.GetSaved(ctx, id)
}
func (s *Service) DeleteSaved(ctx context.Context, id string) error {
	r, e := s.store.Writer.ExecContext(ctx, `DELETE FROM saved_views WHERE id=?`, id)
	if e != nil {
		return dbError("delete saved view", e)
	}
	n, e := r.RowsAffected()
	if e != nil {
		return dbError("delete saved view", e)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "saved view " + id}
	}
	return nil
}
