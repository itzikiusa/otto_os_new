// Package connectionsectionsrepo persists the source global connection tree.
// Scope and workspace partition sibling positions, not parent authorization.
package connectionsectionsrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
	"unicode/utf8"
)

type Section struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	ParentID    *string         `json:"parent_id"`
	Name        string          `json:"name"`
	Position    int64           `json:"position"`
	Scope       string          `json:"scope"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   chronotime.Time `json:"created_at"`
}

var sectionSchema = serdejson.Schema{Name: "ConnectionSection", Fields: []serdejson.Field{
	{Name: "id", Kind: serdejson.String, Required: true}, {Name: "workspace_id", Kind: serdejson.String, Required: true}, {Name: "parent_id", Kind: serdejson.String, Nullable: true}, {Name: "name", Kind: serdejson.String, Required: true}, {Name: "position", Kind: serdejson.Int64, Required: true}, {Name: "scope", Kind: serdejson.String, Required: true}, {Name: "created_by", Kind: serdejson.String, Required: true}, {Name: "created_at", Kind: serdejson.String, Required: true},
}}

func (s *Section) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, sectionSchema)
	if e != nil {
		return e
	}
	var v Section
	for k, dst := range map[string]any{"id": &v.ID, "workspace_id": &v.WorkspaceID, "parent_id": &v.ParentID, "name": &v.Name, "position": &v.Position, "scope": &v.Scope, "created_by": &v.CreatedBy, "created_at": &v.CreatedAt} {
		if raw, ok := fields[k]; ok {
			if e := json.Unmarshal(raw, dst); e != nil {
				return e
			}
		}
	}
	*s = v
	return nil
}

type Repo struct{ store *state.Store }

func New(store *state.Store) *Repo { return &Repo{store} }
func (r *Repo) UsesStore(store *state.Store) bool {
	return r != nil && store != nil && r.store == store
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

type scanner interface{ Scan(...any) error }
type text struct {
	required *string
	nullable **string
}

func (t text) Scan(v any) error {
	if v == nil && t.nullable != nil {
		*t.nullable = nil
		return nil
	}
	s, ok := v.(string)
	if !ok || !utf8.ValidString(s) {
		return fmt.Errorf("SQLite String requires valid UTF-8 TEXT, got %T", v)
	}
	if t.nullable != nil {
		*t.nullable = &s
	} else {
		*t.required = s
	}
	return nil
}

type integer struct{ value *int64 }

func (i integer) Scan(v any) error {
	n, ok := v.(int64)
	if !ok {
		return fmt.Errorf("SQLite i64 requires INTEGER, got %T", v)
	}
	*i.value = n
	return nil
}

const columns = "id, workspace_id, parent_id, name, position, scope, created_by, created_at"

func read(row scanner) (Section, error) {
	var s Section
	var ts string
	if e := row.Scan(text{required: &s.ID}, text{required: &s.WorkspaceID}, text{nullable: &s.ParentID}, text{required: &s.Name}, integer{&s.Position}, text{required: &s.Scope}, text{required: &s.CreatedBy}, text{required: &ts}); e != nil {
		return s, e
	}
	t, e := chronotime.ParseRFC3339(ts)
	if e != nil {
		return s, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", ts, e)}
	}
	s.CreatedAt = t
	return s, nil
}
func (r *Repo) Create(ctx context.Context, ws string, parent *string, name, scope, user string) (Section, error) {
	var position int64
	if e := r.store.Reader.QueryRowContext(ctx, `SELECT COALESCE(MAX(position) + 1, 0) AS p FROM connection_sections WHERE workspace_id = ? AND parent_id IS ? AND scope = ?`, ws, parent, scope).Scan(integer{&position}); e != nil {
		return Section{}, dbError("section position", e)
	}
	id := core.NewID()
	_, e := r.store.Writer.ExecContext(ctx, `INSERT INTO connection_sections (id, workspace_id, parent_id, name, position, scope, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, ws, parent, name, position, scope, user, chronotime.Now().RFC3339())
	if e != nil {
		return Section{}, dbError("create section", e)
	}
	return r.Get(ctx, id)
}
func (r *Repo) Get(ctx context.Context, id string) (Section, error) {
	v, e := read(r.store.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM connection_sections WHERE id = ?", id))
	if e != nil {
		var c core.Error
		if errors.As(e, &c) {
			return v, e
		}
		return v, dbError("section", e)
	}
	return v, nil
}
func (r *Repo) list(ctx context.Context, q string, args ...any) ([]Section, error) {
	rows, e := r.store.Reader.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, dbError("sections", e)
	}
	defer rows.Close()
	out := []Section{}
	for rows.Next() {
		v, e := read(rows)
		if e != nil {
			var c core.Error
			if errors.As(e, &c) {
				return nil, e
			}
			return nil, dbError("sections", e)
		}
		out = append(out, v)
	}
	return out, dbError("sections", rows.Err())
}
func (r *Repo) ListForWS(ctx context.Context, ws, scope string) ([]Section, error) {
	return r.list(ctx, "SELECT "+columns+" FROM connection_sections WHERE workspace_id = ? AND scope = ? ORDER BY position, name", ws, scope)
}
func (r *Repo) ListAll(ctx context.Context) ([]Section, error) {
	return r.list(ctx, "SELECT "+columns+" FROM connection_sections ORDER BY position, name")
}
func (r *Repo) Rename(ctx context.Context, id, name string) (Section, error) {
	if _, e := r.store.Writer.ExecContext(ctx, "UPDATE connection_sections SET name = ? WHERE id = ?", name, id); e != nil {
		return Section{}, dbError("rename section", e)
	}
	return r.Get(ctx, id)
}

// The two writes are deliberately separate, as in source: clearing direct
// references is committed even if a later delete fails. FKs clear descendants.
func (r *Repo) Delete(ctx context.Context, id string) error {
	if _, e := r.store.Writer.ExecContext(ctx, "UPDATE connections SET section_id = NULL WHERE section_id = ?", id); e != nil {
		return dbError("clear section refs", e)
	}
	_, e := r.store.Writer.ExecContext(ctx, "DELETE FROM connection_sections WHERE id = ?", id)
	return dbError("delete section", e)
}
func (r *Repo) write(ctx context.Context, begin, commit string, fn func(*sql.Tx) error) error {
	entered, finished := false, false
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; e := fn(tx); finished = e == nil; return e })
	if e == nil {
		return nil
	}
	if !entered {
		return dbError(begin, e)
	}
	if finished {
		return dbError(commit, e)
	}
	return e
}
func (r *Repo) Reparent(ctx context.Context, id string, parent *string) (Section, error) {
	var result Section
	e := r.write(ctx, "reparent begin", "reparent commit", func(tx *sql.Tx) error {
		var exists bool
		if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM connection_sections WHERE id = ?)", id).Scan(&exists); e != nil {
			return dbError("reparent section", e)
		}
		if !exists {
			return core.Error{Kind: core.NotFound, Detail: "connection section " + id}
		}
		cursor := parent
		visited := map[string]bool{}
		for cursor != nil {
			ancestor := *cursor
			if ancestor == id || visited[ancestor] {
				return core.Error{Kind: core.Invalid, Detail: "cannot move a section into a cyclic parent chain"}
			}
			visited[ancestor] = true
			var next *string
			e := tx.QueryRowContext(ctx, "SELECT parent_id FROM connection_sections WHERE id = ?", ancestor).Scan(text{nullable: &next})
			if errors.Is(e, sql.ErrNoRows) {
				return core.Error{Kind: core.NotFound, Detail: "connection section " + ancestor}
			}
			if e != nil {
				return dbError("reparent ancestor", e)
			}
			cursor = next
		}
		if _, e := tx.ExecContext(ctx, "UPDATE connection_sections SET parent_id = ? WHERE id = ?", parent, id); e != nil {
			return dbError("reparent section", e)
		}
		var e error
		result, e = read(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM connection_sections WHERE id = ?", id))
		if e != nil {
			var c core.Error
			if errors.As(e, &c) {
				return e
			}
			return dbError("reparent section", e)
		}
		return nil
	})
	return result, e
}
func (r *Repo) Reorder(ctx context.Context, ws string, ids []string) error {
	return r.write(ctx, "reorder begin", "reorder commit", func(tx *sql.Tx) error {
		for i, id := range ids {
			if _, e := tx.ExecContext(ctx, "UPDATE connection_sections SET position = ? WHERE id = ? AND workspace_id = ?", int64(i), id, ws); e != nil {
				return dbError("reorder section", e)
			}
		}
		return nil
	})
}
