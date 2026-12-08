package projectsrepo

import (
	"context"
	"otto/internal/sessionmodel"
)

// SessionCursor deliberately retains original SQLite TEXT spelling; reformatting
// a decoded UTC timestamp would change the lexical keyset page boundary.
type SessionCursor struct{ At, ID string }
type ProjectSessionPage struct {
	Items []sessionmodel.Session
	Next  *SessionCursor
}
type cursorScanner struct {
	row interface{ Scan(...any) error }
	at  *string
}

func (c cursorScanner) Scan(dest ...any) error { return c.row.Scan(append(dest, c.at)...) }
func (r *Repository) SessionPage(ctx context.Context, id, workspace string, owner *string, before *SessionCursor, limit int64) (ProjectSessionPage, error) {
	q := "SELECT " + sessionmodel.Columns() + ",last_active_at FROM sessions WHERE workspace_id=? AND json_extract(meta_json, '$.project_id')=?"
	args := []any{workspace, id}
	if owner != nil {
		q += " AND created_by=?"
		args = append(args, *owner)
	}
	if before != nil {
		q += " AND (last_active_at < ? OR (last_active_at = ? AND id < ?))"
		args = append(args, before.At, before.At, before.ID)
	}
	q += " ORDER BY last_active_at DESC, id DESC LIMIT ?"
	args = append(args, max(int64(1), min(int64(500), limit)))
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return ProjectSessionPage{}, projectError("project sessions", e)
	}
	defer rows.Close()
	page := ProjectSessionPage{Items: []sessionmodel.Session{}}
	for rows.Next() {
		var at string
		s, e := sessionmodel.ScanRow(cursorScanner{rows, &at})
		if e != nil {
			return ProjectSessionPage{}, preserveProjectError("project sessions", e)
		}
		page.Items = append(page.Items, s)
		page.Next = &SessionCursor{At: at, ID: s.ID}
	}
	if e = rows.Err(); e != nil {
		return ProjectSessionPage{}, projectError("project sessions", e)
	}
	return page, nil
}
func (r *Repository) Sessions(ctx context.Context, id, workspace string, limit int64) ([]sessionmodel.Session, error) {
	p, e := r.SessionPage(ctx, id, workspace, nil, nil, limit)
	return p.Items, e
}
