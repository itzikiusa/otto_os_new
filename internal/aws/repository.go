package aws

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"otto/internal/chronotime"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/serdejson"
	"otto/internal/state"
)

type AccountRow struct {
	ID, Name, AuthMode    string
	Profile               *string
	Region                string
	Params                json.RawMessage
	SecretRef             *string
	Identity, Permissions *json.RawMessage
	PermissionsCheckedAt  *chronotime.Time
	Environment           Environment
	CreatedBy             *string
	CreatedAt, UpdatedAt  chronotime.Time
	LastUsedAt            *chronotime.Time
}
type NewAccount struct {
	Name, AuthMode string
	Profile        *string
	Region         string
	Params         json.RawMessage
	SecretRef      *string
	Environment    Environment
	CreatedBy      *string
}
type NullableString struct {
	Set   bool
	Value *string
}
type AccountPatch struct {
	Name, AuthMode *string
	Profile        NullableString
	Region         *string
	Params         *json.RawMessage
	SecretRef      NullableString
	Environment    *Environment
}
type AccountRepo struct{ store *state.Store }

func NewAccountRepo(store *state.Store) *AccountRepo { return &AccountRepo{store: store} }

const accountColumns = "id,name,auth_mode,profile,region,params_json,secret_ref,identity_json,permissions_json,permissions_checked_at,environment,created_by,created_at,updated_at,last_used_at"

type rowScanner interface{ Scan(...any) error }

func dbError(label string, e error) error {
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: label}
	}
	return core.Error{Kind: core.Internal, Detail: label + ": " + e.Error()}
}
func timestamp(raw string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(raw)
	if e != nil {
		return v, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", raw, e)}
	}
	return v, nil
}
func jsonColumn(raw string) (json.RawMessage, error) {
	v, e := serdejson.ParseValue([]byte(raw))
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "bad json column: " + e.Error()}
	}
	return v, nil
}
func nullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
func scanAccount(row rowScanner) (AccountRow, error) {
	var a AccountRow
	var profile, secret, identity, permissions, checked, creator, last sql.NullString
	var params, environment, created, updated string
	if e := row.Scan(&a.ID, &a.Name, &a.AuthMode, &profile, &a.Region, &params, &secret, &identity, &permissions, &checked, &environment, &creator, &created, &updated, &last); e != nil {
		return a, e
	}
	a.Profile = nullString(profile)
	a.SecretRef = nullString(secret)
	a.CreatedBy = nullString(creator)
	var e error
	if a.Params, e = jsonColumn(params); e != nil {
		return a, e
	}
	if identity.Valid {
		v, e := jsonColumn(identity.String)
		if e != nil {
			return a, e
		}
		a.Identity = &v
	}
	if permissions.Valid {
		v, e := jsonColumn(permissions.String)
		if e != nil {
			return a, e
		}
		a.Permissions = &v
	}
	if checked.Valid {
		v, e := timestamp(checked.String)
		if e != nil {
			return a, e
		}
		a.PermissionsCheckedAt = &v
	}
	if a.Environment, _ = connectionsrepo.ParseEnvironment(environment); a.Environment == "" {
		return a, core.Error{Kind: core.Internal, Detail: "bad aws account environment"}
	}
	if a.CreatedAt, e = timestamp(created); e != nil {
		return a, e
	}
	if a.UpdatedAt, e = timestamp(updated); e != nil {
		return a, e
	}
	if last.Valid {
		v, e := timestamp(last.String)
		if e != nil {
			return a, e
		}
		a.LastUsedAt = &v
	}
	return a, nil
}
func encodeColumn(raw json.RawMessage) (string, error) {
	if raw == nil {
		return "null", nil
	}
	if _, e := serdejson.ParseValue(raw); e != nil {
		return "", core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	return string(raw), nil
}
func (r *AccountRepo) write(ctx context.Context, label, query string, args ...any) error {
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, query, args...); return e })
	if e != nil {
		return dbError(label, e)
	}
	return nil
}
func (r *AccountRepo) Create(ctx context.Context, a NewAccount) (AccountRow, error) {
	params, e := encodeColumn(a.Params)
	if e != nil {
		return AccountRow{}, e
	}
	id, now := core.NewID(), chronotime.Now().RFC3339()
	e = r.write(ctx, "create aws account", `INSERT INTO aws_accounts(id,name,auth_mode,profile,region,params_json,secret_ref,environment,created_by,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, a.Name, a.AuthMode, a.Profile, a.Region, params, a.SecretRef, a.Environment.String(), a.CreatedBy, now, now)
	if e != nil {
		return AccountRow{}, e
	}
	return r.Get(ctx, id)
}
func (r *AccountRepo) Get(ctx context.Context, id string) (AccountRow, error) {
	a, e := scanAccount(r.store.Reader.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM aws_accounts WHERE id=?", id))
	if e != nil {
		var typed core.Error
		if errors.As(e, &typed) {
			return AccountRow{}, e
		}
		return AccountRow{}, dbError("aws account", e)
	}
	return a, nil
}
func (r *AccountRepo) List(ctx context.Context) ([]AccountRow, error) {
	rows, e := r.store.Reader.QueryContext(ctx, "SELECT "+accountColumns+" FROM aws_accounts ORDER BY name,created_at")
	if e != nil {
		return nil, dbError("aws accounts", e)
	}
	defer rows.Close()
	out := []AccountRow{}
	for rows.Next() {
		a, e := scanAccount(rows)
		if e != nil {
			slog.Warn("skipping unparseable aws account row", "id", a.ID, "error", e)
			continue
		}
		out = append(out, a)
	}
	if e := rows.Err(); e != nil {
		return nil, dbError("aws accounts", e)
	}
	return out, nil
}
func (r *AccountRepo) Update(ctx context.Context, id string, p AccountPatch) (AccountRow, error) {
	if _, e := r.Get(ctx, id); e != nil {
		return AccountRow{}, e
	}
	var params any
	if p.Params != nil {
		s, e := encodeColumn(*p.Params)
		if e != nil {
			return AccountRow{}, e
		}
		params = s
	}
	var env any
	if p.Environment != nil {
		env = p.Environment.String()
	}
	e := r.write(ctx, "update aws account", `UPDATE aws_accounts SET name=COALESCE(?,name),auth_mode=COALESCE(?,auth_mode),profile=CASE WHEN ? THEN ? ELSE profile END,region=COALESCE(?,region),params_json=COALESCE(?,params_json),secret_ref=CASE WHEN ? THEN ? ELSE secret_ref END,environment=COALESCE(?,environment),updated_at=? WHERE id=?`, p.Name, p.AuthMode, p.Profile.Set, p.Profile.Value, p.Region, params, p.SecretRef.Set, p.SecretRef.Value, env, chronotime.Now().RFC3339(), id)
	if e != nil {
		return AccountRow{}, e
	}
	return r.Get(ctx, id)
}
func (r *AccountRepo) Delete(ctx context.Context, id string) error {
	var n int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, "DELETE FROM aws_accounts WHERE id=?", id)
		if e == nil {
			n, e = res.RowsAffected()
		}
		return e
	})
	if e != nil {
		return dbError("delete aws account", e)
	}
	if n == 0 {
		return core.Error{Kind: core.NotFound, Detail: "aws account"}
	}
	return nil
}
func (r *AccountRepo) SetIdentity(ctx context.Context, id string, value json.RawMessage) error {
	v, e := encodeColumn(value)
	if e != nil {
		return e
	}
	return r.write(ctx, "update aws account identity", "UPDATE aws_accounts SET identity_json=? WHERE id=?", v, id)
}
func (r *AccountRepo) SetPermissions(ctx context.Context, id string, value json.RawMessage) error {
	v, e := encodeColumn(value)
	if e != nil {
		return e
	}
	return r.write(ctx, "update aws account permissions", "UPDATE aws_accounts SET permissions_json=?,permissions_checked_at=? WHERE id=?", v, chronotime.Now().RFC3339(), id)
}
func (r *AccountRepo) TouchUsed(ctx context.Context, id string) {
	_ = r.write(ctx, "touch aws account", "UPDATE aws_accounts SET last_used_at=? WHERE id=?", chronotime.Now().RFC3339(), id)
}
