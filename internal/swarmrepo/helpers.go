package swarmrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"strings"
)

func pick[T any](patch *T, current T) T {
	if patch != nil {
		return *patch
	}
	return current
}
func jsonText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "null", nil
	}
	value, e := orderedjson.Decode(raw)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json input: " + e.Error()}
	}
	out, e := orderedjson.Marshal(value)
	return string(out), e
}

// Only explicitly named trusted field adapters call this observer. It validates
// and serializes an already materialized source Value without interpreting its
// canonical f64 text as fresh external input.
func materializedJSONText(raw json.RawMessage) (string, error) {
	value, e := orderedjson.DecodeMaterialized(raw)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "bad json input: " + e.Error()}
	}
	out, e := orderedjson.Marshal(value)
	return string(out), e
}
func optionalJSONText(raw *json.RawMessage) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	s, e := jsonText(*raw)
	return &s, e
}

// Row JSON is already the source Value's canonical serialization. An absent
// patch retains that projection, as Value::to_string does, instead of feeding
// its f64 decimal back through the source input parser. Present patches are
// fresh input and still materialize exactly once through jsonText.
func patchedJSONText(patch *json.RawMessage, current json.RawMessage) (string, error) {
	if patch == nil {
		return string(current), nil
	}
	return jsonText(*patch)
}

func materializedOptionalJSONText(raw *json.RawMessage) *string {
	if raw == nil {
		return nil
	}
	s := string(*raw)
	return &s
}

func patchedOptionalJSONText(patch **json.RawMessage, current *json.RawMessage) (*string, error) {
	if patch == nil {
		return materializedOptionalJSONText(current), nil
	}
	return optionalJSONText(*patch)
}
func optionalTimestamp(t *chronotime.Time) *string {
	if t == nil {
		return nil
	}
	s := t.RFC3339()
	return &s
}
func dbUnique(label, conflict string, e error) error {
	var se sqlite3.Error
	if errors.As(e, &se) && (se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
		return core.Error{Kind: core.Conflict, Detail: conflict}
	}
	return convertedError(label, e)
}
func (r *Repository) exec(ctx context.Context, label, query string, args ...any) (int64, error) {
	return r.execUnique(ctx, label, "", query, args...)
}
func (r *Repository) execUnique(ctx context.Context, label, conflict, query string, args ...any) (int64, error) {
	var n int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		result, e := tx.ExecContext(ctx, query, args...)
		if e != nil {
			return e
		}
		n, e = result.RowsAffected()
		return e
	})
	if e != nil {
		if conflict != "" {
			return 0, dbUnique(label, conflict, e)
		}
		return 0, convertedError(label, e)
	}
	return n, nil
}

// Store owns writer admission/BEGIN IMMEDIATE. Preserve the source operation's
// begin/body/commit labels while every failure or cancellation rolls it back.
func (r *Repository) transaction(ctx context.Context, begin, commit string, fn func(*sql.Tx) error) error {
	phase := begin
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := fn(tx); e != nil {
			return e
		}
		phase = commit
		return nil
	})
	if e != nil {
		return convertedError(phase, e)
	}
	return nil
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func queryRows[T any](ctx context.Context, db queryer, label, query string, scan func(scanner) (T, error), args ...any) ([]T, error) {
	rows, e := db.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError(label, e)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, e := scan(rows)
		if e != nil {
			return nil, convertedError(label, e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError(label, e)
	}
	return out, nil
}
func txExec(ctx context.Context, tx *sql.Tx, label, query string, args ...any) (int64, error) {
	res, e := tx.ExecContext(ctx, query, args...)
	if e != nil {
		return 0, dbError(label, e)
	}
	n, e := res.RowsAffected()
	if e != nil {
		return 0, dbError(label, e)
	}
	return n, nil
}

// MergeAgentSchedule preserves source server-owned cursor keys and re-arms only
// cadence/timezone changes or a disabled→enabled transition. Missing and JSON
// null remain distinct while schedule values use the shared source Value Eq.
func MergeAgentSchedule(cur *json.RawMessage, incoming json.RawMessage, now string) (json.RawMessage, error) {
	next, e := orderedjson.Decode(incoming)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json input: " + e.Error()}
	}
	obj, ok := next.(*orderedjson.Object)
	if !ok {
		return orderedjson.Marshal(next)
	}
	obj.Remove("last_run")
	obj.Remove("armed_at")
	var current any
	if cur != nil {
		current, e = orderedjson.DecodeMaterialized(*cur)
		if e != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "bad json input: " + e.Error()}
		}
	}
	old, _ := current.(*orderedjson.Object)
	enabled := func(o *orderedjson.Object) bool { v, _ := o.Get("enabled"); b, _ := v.(bool); return b }
	rearm := old == nil || (!enabled(old) && enabled(obj))
	if !rearm {
		for _, k := range []string{"cadence", "every_min", "at", "weekday", "expr", "timezone"} {
			a, hasA := old.Get(k)
			b, hasB := obj.Get(k)
			if hasA != hasB || !expr.ValueEqual(a, b) {
				rearm = true
				break
			}
		}
	}
	if last, ok := old.Get("last_run"); ok && last != nil {
		obj.Set("last_run", last)
	}
	if rearm {
		obj.Set("armed_at", now)
	} else if armed, ok := old.Get("armed_at"); ok && armed != nil {
		obj.Set("armed_at", armed)
	}
	return orderedjson.Marshal(obj)
}
func prefixedColumns(alias, columns string) string {
	parts := strings.Split(columns, ",")
	for i := range parts {
		parts[i] = alias + "." + parts[i]
	}
	return strings.Join(parts, ",")
}
