// Package namethemesrepo persists source custom themes and per-user selection.
// Built-ins and name allocation belong to sessions/names; this repository does
// not validate labels or theme IDs and does not impose quotas.
package namethemesrepo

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
)

type CustomTheme struct {
	ID        string          `json:"id"`
	OwnerID   string          `json:"owner_id"`
	Label     string          `json:"label"`
	Names     []string        `json:"names"`
	CreatedAt chronotime.Time `json:"created_at"`
}

var namesField = serdejson.Field{Name: "names", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.String}}
var themeSchema = serdejson.Schema{Name: "CustomTheme", Fields: []serdejson.Field{{Name: "id", Kind: serdejson.String, Required: true}, {Name: "owner_id", Kind: serdejson.String, Required: true}, {Name: "label", Kind: serdejson.String, Required: true}, namesField, {Name: "created_at", Kind: serdejson.String, Required: true}}}

func (t *CustomTheme) UnmarshalJSON(raw []byte) error {
	f, e := serdejson.Parse(raw, themeSchema)
	if e != nil {
		return e
	}
	var v CustomTheme
	for k, dst := range map[string]any{"id": &v.ID, "owner_id": &v.OwnerID, "label": &v.Label, "names": &v.Names, "created_at": &v.CreatedAt} {
		if e := json.Unmarshal(f[k], dst); e != nil {
			return e
		}
	}
	*t = v
	return nil
}
func (t CustomTheme) MarshalJSON() ([]byte, error) {
	type wire CustomTheme
	if t.Names == nil {
		t.Names = []string{}
	}
	return json.Marshal(wire(t))
}

type NameThemesRepo struct{ pool *state.Store }
type Repository = NameThemesRepo

func New(pool *state.Store) *NameThemesRepo { return &NameThemesRepo{pool} }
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

func readTheme(s scanner) (CustomTheme, error) {
	var t CustomTheme
	var raw, ts string
	if e := s.Scan(&t.ID, &t.OwnerID, &t.Label, &raw, &ts); e != nil {
		return t, e
	}
	t.Names = []string{}
	if _, e := serdejson.Parse([]byte(`{"names":`+raw+`}`), serdejson.Schema{Name: "Names", Fields: []serdejson.Field{namesField}}); e == nil {
		_ = json.Unmarshal([]byte(raw), &t.Names)
	}
	v, e := chronotime.ParseRFC3339(ts)
	if e != nil {
		return CustomTheme{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", ts, e)}
	}
	t.CreatedAt = v
	return t, nil
}

const columns = "id, owner_id, label, names_json, created_at"

func (r *NameThemesRepo) ListForOwner(ctx context.Context, owner string) ([]CustomTheme, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT "+columns+" FROM name_themes WHERE owner_id = ? ORDER BY created_at DESC", owner)
	if e != nil {
		return nil, dbError("list name themes", e)
	}
	defer rows.Close()
	out := []CustomTheme{}
	for rows.Next() {
		t, e := readTheme(rows)
		if e != nil {
			return nil, dbErrorUnlessCore("list name themes", e)
		}
		out = append(out, t)
	}
	if e := rows.Err(); e != nil {
		return nil, dbError("list name themes", e)
	}
	return out, nil
}
func dbErrorUnlessCore(label string, e error) error {
	var c core.Error
	if errors.As(e, &c) {
		return e
	}
	return dbError(label, e)
}
func (r *NameThemesRepo) Get(ctx context.Context, id string) (CustomTheme, error) {
	t, e := readTheme(r.pool.Reader.QueryRowContext(ctx, "SELECT "+columns+" FROM name_themes WHERE id = ?", id))
	return t, dbErrorUnlessCore("get name theme", e)
}
func encodeNames(names []string) (string, error) {
	if names == nil {
		names = []string{}
	}
	b, e := json.Marshal(names)
	if e != nil {
		return "", core.Error{Kind: core.Internal, Detail: "serialize names: " + e.Error()}
	}
	return string(b), nil
}
func (r *NameThemesRepo) Create(ctx context.Context, owner, label string, names []string) (CustomTheme, error) {
	id := core.NewID()
	now := chronotime.Now().RFC3339()
	raw, e := encodeNames(names)
	if e != nil {
		return CustomTheme{}, e
	}
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO name_themes (id, owner_id, label, names_json, created_at) VALUES (?, ?, ?, ?, ?)`, id, owner, label, raw, now)
		return e
	})
	if e != nil {
		return CustomTheme{}, dbError("create name theme", e)
	}
	return r.Get(ctx, id)
}
func (r *NameThemesRepo) Update(ctx context.Context, id, owner, label string, names []string) (CustomTheme, error) {
	raw, e := encodeNames(names)
	if e != nil {
		return CustomTheme{}, e
	}
	var changed int64
	e = r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE name_themes SET label = ?, names_json = ? WHERE id = ? AND owner_id = ?`, label, raw, id, owner)
		if e != nil {
			return e
		}
		changed, e = res.RowsAffected()
		return e
	})
	if e != nil {
		return CustomTheme{}, dbError("update name theme", e)
	}
	if changed == 0 {
		return CustomTheme{}, core.Error{Kind: core.NotFound, Detail: "name theme " + id}
	}
	return r.Get(ctx, id)
}
func (r *NameThemesRepo) Delete(ctx context.Context, id, owner string) error {
	var changed int64
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `DELETE FROM name_themes WHERE id = ? AND owner_id = ?`, id, owner)
		if e != nil {
			return e
		}
		changed, e = res.RowsAffected()
		return e
	})
	if e != nil {
		return dbError("delete name theme", e)
	}
	if changed == 0 {
		return core.Error{Kind: core.NotFound, Detail: "name theme " + id}
	}
	return nil
}
func (r *NameThemesRepo) Active(ctx context.Context, user string) (*string, error) {
	var value string
	e := r.pool.Reader.QueryRowContext(ctx, `SELECT theme_id FROM name_theme_active WHERE user_id = ?`, user).Scan(&value)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("get active name theme", e)
	}
	return &value, nil
}
func (r *NameThemesRepo) SetActive(ctx context.Context, user, theme string) error {
	now := chronotime.Now().RFC3339()
	e := r.pool.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO name_theme_active (user_id, theme_id, updated_at) VALUES (?, ?, ?) ON CONFLICT (user_id) DO UPDATE SET theme_id = excluded.theme_id, updated_at = excluded.updated_at`, user, theme, now)
		return e
	})
	return dbError("set active name theme", e)
}
