package skillrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	sm "otto/internal/skillmodel"
	"otto/internal/state"
	"unicode/utf8"
)

type evalScanner interface{ Scan(...any) error }

func evalRepoError(label string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func evalRepoExec(ctx context.Context, s *state.Store, label, q string, args ...any) (int64, error) {
	var n int64
	e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, q, args...)
		if e != nil {
			return e
		}
		n, e = res.RowsAffected()
		return e
	})
	return n, evalRepoError(label, e)
}
func evalRepoTx(ctx context.Context, s *state.Store, begin, commit string, fn func(*sql.Tx) error) error {
	phase := begin
	e := s.WithWrite(ctx, func(tx *sql.Tx) error {
		if e := fn(tx); e != nil {
			return e
		}
		phase = commit
		return nil
	})
	return evalRepoError(phase, e)
}
func evalTxExec(ctx context.Context, tx *sql.Tx, label, q string, args ...any) (int64, error) {
	res, e := tx.ExecContext(ctx, q, args...)
	if e != nil {
		return 0, evalRepoError(label, e)
	}
	n, e := res.RowsAffected()
	return n, evalRepoError(label, e)
}
func evalRepoRows[T any](ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, label, q string, scan func(evalScanner) (T, error), args ...any) ([]T, error) {
	rows, e := db.QueryContext(ctx, q, args...)
	if e != nil {
		return nil, evalRepoError(label, e)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, e := scan(rows)
		if e != nil {
			return nil, evalRepoError(label, e)
		}
		out = append(out, v)
	}
	return out, evalRepoError(label, rows.Err())
}
func evalMarshal(v any, label string) (string, error) {
	raw, e := sm.Marshal(v)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
	}
	return string(raw), nil
}
func evalTimestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339Detailed(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %s", raw, e)}
	}
	return v, nil
}
func evalStringList(raw string) []string {
	out := []string{}
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		return out
	}
	a, ok := v.([]any)
	if !ok {
		return out
	}
	for _, item := range a {
		s, ok := item.(string)
		if !ok {
			return []string{}
		}
		out = append(out, s)
	}
	return out
}

// Required SQLx String reads reject BLOB/invalid UTF8 instead of Go's coercion.
// The source try_get(...).unwrap_or_default paths use the explicit fallback
// scanners below and never turn one optional corrupt JSON column into a row error.
type evalText struct{ dest *string }

func (s evalText) Scan(v any) error {
	x, ok := v.(string)
	if !ok || !utf8.ValidString(x) {
		return fmt.Errorf("invalid SQLite TEXT for source String")
	}
	*s.dest = x
	return nil
}

type evalOptText struct{ dest **string }

func (s evalOptText) Scan(v any) error {
	if v == nil {
		*s.dest = nil
		return nil
	}
	var x string
	if e := (evalText{&x}).Scan(v); e != nil {
		return e
	}
	*s.dest = &x
	return nil
}
func evalRepoScan(row evalScanner, args ...any) error {
	out := make([]any, len(args))
	for i, a := range args {
		switch p := a.(type) {
		case *string:
			out[i] = evalText{p}
		case **string:
			out[i] = evalOptText{p}
		default:
			out[i] = a
		}
	}
	return row.Scan(out...)
}

type evalFallbackText struct {
	dest     *string
	fallback string
}

func (s evalFallbackText) Scan(v any) error {
	x, ok := v.(string)
	if !ok || !utf8.ValidString(x) {
		x = s.fallback
	}
	*s.dest = x
	return nil
}

type evalFallbackOptText struct{ dest **string }

func (s evalFallbackOptText) Scan(v any) error {
	x, ok := v.(string)
	if !ok || !utf8.ValidString(x) {
		*s.dest = nil
	} else {
		*s.dest = &x
	}
	return nil
}

type evalFallbackInt struct{ dest *int64 }

func (s evalFallbackInt) Scan(v any) error { x, _ := v.(int64); *s.dest = x; return nil }

type evalFallbackOptInt struct{ dest **int64 }

func (s evalFallbackOptInt) Scan(v any) error {
	x, ok := v.(int64)
	if ok {
		*s.dest = &x
	} else {
		*s.dest = nil
	}
	return nil
}

// SQLx Option<f64> accepts INTEGER and REAL, while failed try_get is absent.
type evalFallbackOptFloat struct{ dest **float64 }

func (s evalFallbackOptFloat) Scan(v any) error {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case int64:
		n = float64(x)
	default:
		*s.dest = nil
		return nil
	}
	*s.dest = &n
	return nil
}
