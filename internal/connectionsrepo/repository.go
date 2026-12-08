package connectionsrepo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type ConnectionsRepo struct{ pool *state.Store }

func New(pool *state.Store) *ConnectionsRepo  { return &ConnectionsRepo{pool: pool} }
func (r *ConnectionsRepo) Pool() *state.Store { return r.pool }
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
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return chronotime.Time{}, internal(fmt.Sprintf("bad timestamp '%s': %v", s, e))
	}
	return v, nil
}
func storageTimestamp(t chronotime.Time) string { return t.RFC3339() }
func now() string                               { return storageTimestamp(chronotime.Now()) }

func paramsJSON(v json.RawMessage) (string, error) {
	if v == nil {
		return "null", nil
	}
	var out bytes.Buffer
	if e := json.Compact(&out, v); e != nil {
		return "", internal("bad json column: " + e.Error())
	}
	return out.String(), nil
}

// Generic SELECT * decoding allows older schemas without recency columns, as
// in the source row mapper. Other parse failures are strict for Get/Update and
// skipped with a warning for lists.
func readRow(rows *sql.Rows) (map[string]any, error) {
	cols, e := rows.Columns()
	if e != nil {
		return nil, e
	}
	values := make([]any, len(cols))
	dest := make([]any, len(cols))
	for i := range values {
		dest[i] = &values[i]
	}
	if e = rows.Scan(dest...); e != nil {
		return nil, e
	}
	m := make(map[string]any, len(cols))
	for i, k := range cols {
		m[k] = values[i]
	}
	return m, nil
}
func text(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case []byte:
		return string(s)
	default:
		return fmt.Sprint(s)
	}
}
func optional(v any) *string {
	if v == nil {
		return nil
	}
	s := text(v)
	return &s
}
func integer(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case bool:
		if n {
			return 1
		}
	}
	return 0
}
func rowConnection(m map[string]any) (Connection, error) {
	c := Connection{ID: text(m["id"]), WorkspaceID: optional(m["workspace_id"]), Name: text(m["name"]), SecretRef: optional(m["secret_ref"]), FirstCommand: optional(m["first_command"]), SectionID: optional(m["section_id"]), ReadOnly: integer(m["read_only"]) != 0, CreatedBy: text(m["created_by"]), Pinned: integer(m["pinned"]) != 0}
	var ok bool
	c.Kind, ok = ParseConnectionKind(text(m["kind"]))
	if !ok {
		return Connection{}, internal("bad connection kind")
	}
	raw := text(m["params_json"])
	if _, e := serdejson.ParseValue([]byte(raw)); e != nil {
		return Connection{}, internal("bad json column: " + e.Error())
	}
	c.Params = json.RawMessage(raw)
	c.Environment, ok = ParseEnvironment(text(m["environment"]))
	if !ok {
		return Connection{}, internal("bad connection environment")
	}
	var e error
	c.CreatedAt, e = timestamp(text(m["created_at"]))
	if e != nil {
		return Connection{}, e
	}
	if s := optional(m["last_opened_at"]); s != nil {
		if v, e := timestamp(*s); e == nil {
			c.LastOpenedAt = &v
		}
	}
	return c, nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func get(ctx context.Context, q queryer, id, label string) (Connection, error) {
	rows, e := q.QueryContext(ctx, "SELECT * FROM connections WHERE id = ?", id)
	if e != nil {
		return Connection{}, dbError(label, e)
	}
	defer rows.Close()
	if !rows.Next() {
		if e = rows.Err(); e == nil {
			e = sql.ErrNoRows
		}
		return Connection{}, dbError(label, e)
	}
	m, e := readRow(rows)
	if e != nil {
		return Connection{}, dbError(label, e)
	}
	return rowConnection(m)
}
func (r *ConnectionsRepo) Get(ctx context.Context, id string) (Connection, error) {
	return get(ctx, r.pool.Reader, id, "connection")
}
func (r *ConnectionsRepo) Create(ctx context.Context, c NewConnection) (Connection, error) {
	id := core.NewID()
	params, e := paramsJSON(c.Params)
	if e != nil {
		return Connection{}, e
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO connections (id, workspace_id, name, kind, params_json, secret_ref,
 first_command, section_id, environment, read_only, created_by, created_at)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, c.WorkspaceID, c.Name, c.Kind.String(), params, c.SecretRef, c.FirstCommand, c.SectionID, c.Environment.String(), c.ReadOnly, c.CreatedBy, now())
		return e
	})
	if e != nil {
		return Connection{}, dbError("create connection", e)
	}
	return r.Get(ctx, id)
}

const visibleSQL = `SELECT * FROM connections WHERE workspace_id = ? OR workspace_id IS NULL ORDER BY pinned DESC, last_opened_at DESC NULLS LAST, name`
const ownerSQL = `SELECT * FROM connections WHERE (workspace_id = ? OR workspace_id IS NULL) AND created_by = ? ORDER BY pinned DESC, last_opened_at DESC NULLS LAST, name`

func (r *ConnectionsRepo) list(ctx context.Context, query, label string, args ...any) ([]Connection, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := make([]Connection, 0)
	for rows.Next() {
		m, e := readRow(rows)
		if e != nil {
			return nil, dbError(label, e)
		}
		c, e := rowConnection(m)
		if e != nil {
			slog.Warn("skipping unparseable connection row", "id", m["id"], "kind", m["kind"], "error", e)
			continue
		}
		out = append(out, c)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	return out, nil
}
func (r *ConnectionsRepo) ListVisible(ctx context.Context, ws string) ([]Connection, error) {
	return r.list(ctx, visibleSQL, "connections", ws)
}
func (r *ConnectionsRepo) ListVisibleFor(ctx context.Context, ws, callerID string) ([]Connection, error) {
	return r.list(ctx, ownerSQL, "connections for user", ws, callerID)
}
func (r *ConnectionsRepo) StampOpened(ctx context.Context, id string) {
	_ = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE connections SET last_opened_at = ? WHERE id = ?", now(), id)
		return e
	})
}
func (r *ConnectionsRepo) SetPinned(ctx context.Context, id string, pinned bool) (Connection, error) {
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "UPDATE connections SET pinned = ? WHERE id = ?", pinned, id)
		return e
	})
	if e != nil {
		return Connection{}, dbError("pin connection", e)
	}
	return r.Get(ctx, id)
}

// transaction preserves the source's separate begin/statement/commit contexts.
func (r *ConnectionsRepo) transaction(ctx context.Context, label string, fn func(*sql.Tx) error) error {
	entered, completed := false, false
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; e := fn(tx); completed = e == nil; return e })
	if e == nil {
		return nil
	}
	if !entered {
		return dbError(label+" begin", e)
	}
	if completed {
		return dbError(label+" commit", e)
	}
	return e
}
func (r *ConnectionsRepo) Update(ctx context.Context, id string, u Update) (Connection, error) {
	var c Connection
	e := r.transaction(ctx, "update connection", func(tx *sql.Tx) error {
		exec := func(column string, value any) error {
			_, e := tx.ExecContext(ctx, "UPDATE connections SET "+column+" = ? WHERE id = ?", value, id)
			return dbError("update connection", e)
		}
		if u.Name != nil {
			if e := exec("name", *u.Name); e != nil {
				return e
			}
		}
		if u.Params != nil {
			v, e := paramsJSON(*u.Params)
			if e != nil {
				return e
			}
			if e = exec("params_json", v); e != nil {
				return e
			}
		}
		if u.SecretRef.Set {
			if e := exec("secret_ref", u.SecretRef.Value); e != nil {
				return e
			}
		}
		if u.FirstCommand.Set {
			if e := exec("first_command", u.FirstCommand.Value); e != nil {
				return e
			}
		}
		if u.SectionID.Set {
			if e := exec("section_id", u.SectionID.Value); e != nil {
				return e
			}
		}
		if u.Environment != nil {
			if e := exec("environment", u.Environment.String()); e != nil {
				return e
			}
		}
		if u.ReadOnly != nil {
			if e := exec("read_only", *u.ReadOnly); e != nil {
				return e
			}
		}
		var e error
		c, e = get(ctx, tx, id, "updated connection")
		return e
	})
	return c, e
}
func (r *ConnectionsRepo) Delete(ctx context.Context, id string) error {
	return r.transaction(ctx, "delete connection", func(tx *sql.Tx) error {
		for _, step := range []struct{ sql, label string }{
			{"DELETE FROM db_widgets WHERE connection_id = ?", "delete connection widgets"},
			{"DELETE FROM db_query_history WHERE connection_id = ?", "delete connection history"},
			{"UPDATE db_saved_queries SET connection_id = NULL WHERE connection_id = ?", "detach connection saved queries"},
			{"DELETE FROM connections WHERE id = ?", "delete connection"},
		} {
			if _, e := tx.ExecContext(ctx, step.sql, id); e != nil {
				return dbError(step.label, e)
			}
		}
		return nil
	})
}
