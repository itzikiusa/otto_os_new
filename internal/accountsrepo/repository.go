package accountsrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-sqlite3"
	"otto/internal/core"
	"otto/internal/state"
)

type ProviderAccountsRepo struct{ pool *state.Store }

func New(pool *state.Store) *ProviderAccountsRepo { return &ProviderAccountsRepo{pool: pool} }

func dbError(context string, e error) error {
	if errors.Is(e, sql.ErrNoRows) {
		return core.Error{Kind: core.NotFound, Detail: context}
	}
	return core.Error{Kind: core.Internal, Detail: context + ": " + e.Error()}
}

type scanner interface{ Scan(...any) error }

func accountRow(row scanner) (ProviderAccount, error) {
	var a ProviderAccount
	var stamp string
	if e := row.Scan(&a.ID, &a.Provider, &a.Label, &stamp); e != nil {
		return a, e
	}
	t, e := chronotime.ParseRFC3339(stamp)
	if e != nil {
		return ProviderAccount{}, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad timestamp '%s': %v", stamp, e)}
	}
	a.CreatedAt = t
	return a, nil
}
func (r *ProviderAccountsRepo) List(ctx context.Context, owner string) ([]ProviderAccount, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, `SELECT id, provider, label, created_at FROM provider_accounts WHERE user_id = ? ORDER BY provider, label`, owner)
	if e != nil {
		return nil, dbError("list provider accounts", e)
	}
	defer rows.Close()
	accounts := make([]ProviderAccount, 0)
	for rows.Next() {
		a, e := accountRow(rows)
		if e != nil {
			return nil, e
		}
		accounts = append(accounts, a)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("list provider accounts", e)
	}
	return accounts, nil
}
func (r *ProviderAccountsRepo) Get(ctx context.Context, owner, id string) (ProviderAccount, error) {
	a, e := accountRow(r.pool.Reader.QueryRowContext(ctx, `SELECT id, provider, label, created_at FROM provider_accounts WHERE user_id = ? AND id = ?`, owner, id))
	if errors.Is(e, sql.ErrNoRows) {
		return ProviderAccount{}, core.Error{Kind: core.NotFound, Detail: "provider account is missing or belongs to another user; choose an account you own"}
	}
	if e != nil {
		var domain core.Error
		if errors.As(e, &domain) {
			return ProviderAccount{}, e
		}
		return ProviderAccount{}, dbError("get provider account", e)
	}
	return a, nil
}
func (r *ProviderAccountsRepo) Create(ctx context.Context, owner, provider, label string) (ProviderAccount, error) {
	label = strings.TrimSpace(label)
	if (provider != "claude" && provider != "codex") || label == "" || utf8.RuneCountInString(label) > 80 {
		return ProviderAccount{}, core.Error{Kind: core.Invalid, Detail: "choose Claude or Codex and an account label of 1–80 characters"}
	}
	a := ProviderAccount{ID: core.NewID(), Provider: provider, Label: label, CreatedAt: chronotime.Now()}
	_, e := r.pool.Writer.ExecContext(ctx, `INSERT INTO provider_accounts (id, user_id, provider, label, created_at) VALUES (?, ?, ?, ?, ?)`, a.ID, owner, provider, label, a.CreatedAt.RFC3339())
	if e != nil {
		var db sqlite3.Error
		if errors.As(e, &db) && (db.ExtendedCode == sqlite3.ErrConstraintUnique || db.ExtendedCode == sqlite3.ErrConstraintPrimaryKey) {
			return ProviderAccount{}, core.Error{Kind: core.Conflict, Detail: "an account with this label already exists for that provider"}
		}
		return ProviderAccount{}, dbError("create provider account", e)
	}
	return a, nil
}
