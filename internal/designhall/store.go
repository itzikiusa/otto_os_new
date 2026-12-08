package designhall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mattn/go-sqlite3"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/rustdebug"
	"otto/internal/state"
)

// Store borrows the host database. As in source Store::new, it does not open a
// profile, instantiate BlobStore, own workers, or close the borrowed pool.
type Store struct{ pool *state.Store }

func NewStore(pool *state.Store) *Store { return &Store{pool: pool} }

func databaseError(operation string, err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: operation}
	}
	return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("%s: %v", operation, err)}
}

// Stamp is the source's fixed Nanos/Z storage spelling, distinct from JSON's
// AutoSi spelling. Keep leap seconds lossless through the shared Chrono type.
func Stamp(t chronotime.Time) string {
	raw, _ := t.MarshalText()
	s := strings.TrimSuffix(string(raw), "Z")
	at := strings.LastIndexByte(s, '.')
	if at < 0 {
		return s + ".000000000Z"
	}
	return s + strings.Repeat("0", 9-(len(s)-at-1)) + "Z"
}
func nowStamp() string { return Stamp(chronotime.Now()) }
func valueString(raw json.RawMessage) (string, error) {
	if raw == nil {
		return "null", nil
	}
	v, e := orderedjson.Decode(raw)
	if e != nil {
		return "", databaseError("design.json", e)
	}
	b, e := orderedjson.Marshal(v)
	if e != nil {
		return "", databaseError("design.json", e)
	}
	return string(b), nil
}
func tagsString(tags []string) string {
	if tags == nil {
		return "[]"
	}
	b, _ := json.Marshal(tags)
	s, _ := valueString(b)
	return s
}
func unique(err error) bool {
	var e sqlite3.Error
	return errors.As(err, &e) && (e.ExtendedCode == sqlite3.ErrConstraintUnique || e.ExtendedCode == sqlite3.ErrConstraintPrimaryKey)
}
func debugOption(p *string) string {
	if p == nil {
		return "None"
	}
	return "Some(" + rustdebug.Quote(*p) + ")"
}

type rowScanner interface{ Scan(...any) error }

func (s *Store) write(ctx context.Context, begin, commit string, fn func(*sql.Tx) error) error {
	entered := false
	e := s.pool.WithWrite(ctx, func(tx *sql.Tx) error { entered = true; return fn(tx) })
	if e == nil {
		return nil
	}
	var ce core.Error
	if errors.As(e, &ce) {
		return e
	}
	if entered {
		return databaseError(commit, e)
	}
	return databaseError(begin, e)
}

func timestamp(raw string) (chronotime.Time, error) {
	t, err := chronotime.ParseRFC3339(raw)
	if err != nil {
		return chronotime.Time{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", raw, err)}
	}
	return t, nil
}
