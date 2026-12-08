package issues

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

type Repository struct{ pool *state.Store }
type IssuesRepo = Repository

func NewRepository(store *state.Store) *Repository { return &Repository{pool: store} }

type NewIssueAccount struct {
	UserID                          string
	Provider                        IssueProviderKind
	Label, Email, TokenRef, BaseURL string
	TokenExpiresAt                  *chronotime.Time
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
func invalid(detail string) error  { return core.Error{Kind: core.Invalid, Detail: detail} }
func internal(detail string) error { return core.Error{Kind: core.Internal, Detail: detail} }
func timestamp(s string) (chronotime.Time, error) {
	t, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return t, internal(fmt.Sprintf("bad timestamp '%s': %v", s, e))
	}
	return t, nil
}
func timeArg(t *chronotime.Time) any {
	if t == nil {
		return nil
	}
	return t.RFC3339()
}
func (r *Repository) CreateAccount(ctx context.Context, a NewIssueAccount) (IssueAccount, error) {
	id := core.NewID()
	_, e := r.pool.Writer.ExecContext(ctx, "INSERT INTO issue_accounts (id, user_id, provider, label, username, token_ref, api_base_url, token_expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)", id, a.UserID, string(a.Provider), a.Label, a.Email, a.TokenRef, a.BaseURL, timeArg(a.TokenExpiresAt), chronotime.Now().RFC3339())
	if e != nil {
		return IssueAccount{}, dbError("create issue account", e)
	}
	return r.GetAccount(ctx, id)
}

// Column names, rather than table physical order, mirror SQLx SELECT * access.
func readAccount(rows *sql.Rows) (IssueAccount, error) {
	columns, e := rows.Columns()
	if e != nil {
		return IssueAccount{}, e
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	if e = rows.Scan(dest...); e != nil {
		return IssueAccount{}, e
	}
	fields := make(map[string]any, len(columns))
	for i, c := range columns {
		fields[c] = values[i]
	}
	text := func(name string) (string, error) {
		switch v := fields[name].(type) {
		case string:
			return v, nil
		case []byte:
			return string(v), nil
		default:
			return "", internal("bad issue account column " + name)
		}
	}
	var a IssueAccount
	for _, f := range []struct {
		name string
		dst  *string
	}{{"id", &a.ID}, {"user_id", &a.UserID}, {"label", &a.Label}, {"username", &a.Email}, {"token_ref", &a.TokenRef}} {
		*f.dst, e = text(f.name)
		if e != nil {
			return a, e
		}
	}
	provider, e := text("provider")
	if e != nil {
		return a, e
	}
	var ok bool
	a.Provider, ok = ParseProvider(provider)
	if !ok {
		return a, internal("bad issue provider")
	}
	if fields["api_base_url"] != nil {
		a.BaseURL, e = text("api_base_url")
		if e != nil {
			return a, e
		}
	}
	if fields["token_expires_at"] != nil {
		raw, e := text("token_expires_at")
		if e != nil {
			return a, e
		}
		t, e := timestamp(raw)
		if e != nil {
			return a, e
		}
		a.TokenExpiresAt = &t
	}
	raw, e := text("created_at")
	if e != nil {
		return a, e
	}
	a.CreatedAt, e = timestamp(raw)
	return a, e
}
func (r *Repository) GetAccount(ctx context.Context, id string) (IssueAccount, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, "SELECT * FROM issue_accounts WHERE id = ?", id)
	if e != nil {
		return IssueAccount{}, dbError("issue account", e)
	}
	defer rows.Close()
	if !rows.Next() {
		if e = rows.Err(); e == nil {
			e = sql.ErrNoRows
		}
		return IssueAccount{}, dbError("issue account", e)
	}
	return readAccount(rows)
}
func (r *Repository) list(ctx context.Context, query string, args ...any) ([]IssueAccount, error) {
	rows, e := r.pool.Reader.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, dbError("issue accounts", e)
	}
	defer rows.Close()
	out := []IssueAccount{}
	for rows.Next() {
		a, e := readAccount(rows)
		if e != nil {
			slog.Warn("skipping unreadable issue account", "id", a.ID, "error", e)
			continue
		}
		out = append(out, a)
	}
	if e = rows.Err(); e != nil {
		return nil, dbError("issue accounts", e)
	}
	return out, nil
}
func (r *Repository) ListAccounts(ctx context.Context, userID string) ([]IssueAccount, error) {
	return r.list(ctx, "SELECT * FROM issue_accounts WHERE user_id = ? ORDER BY created_at", userID)
}
func (r *Repository) ListAllAccounts(ctx context.Context) ([]IssueAccount, error) {
	return r.list(ctx, "SELECT * FROM issue_accounts ORDER BY created_at")
}
func (r *Repository) DeleteAccount(ctx context.Context, id string) error {
	_, e := r.pool.Writer.ExecContext(ctx, "DELETE FROM issue_accounts WHERE id = ?", id)
	return dbError("delete issue account", e)
}
func (r *Repository) UpdateAccount(ctx context.Context, id, label, email, tokenRef, baseURL string, expires *chronotime.Time) (IssueAccount, error) {
	_, e := r.pool.Writer.ExecContext(ctx, "UPDATE issue_accounts SET label = ?, username = ?, token_ref = ?, api_base_url = ?, token_expires_at = ? WHERE id = ?", label, email, tokenRef, baseURL, timeArg(expires), id)
	if e != nil {
		return IssueAccount{}, dbError("update issue account", e)
	}
	return r.GetAccount(ctx, id)
}
