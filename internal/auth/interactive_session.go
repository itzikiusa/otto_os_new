package auth

import (
	"context"
	"database/sql"

	"otto/internal/chronotime"
	"otto/internal/rbac"
)

type interactiveSessionReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// ValidateInteractiveSession qualifies only an existing ordinary interactive
// session for selected full-profile continuity. It never authenticates a new
// request, fills a cache, changes expiry/last_seen, or issues/revokes a token.
// Actual destination requests still use Authenticate and its ordinary policy.
func (r *Repo) ValidateInteractiveSession(ctx context.Context, raw, expectedUser string) error {
	if r == nil || r.store == nil || r.store.Reader == nil {
		return unauthorized()
	}
	return validateInteractiveSession(ctx, r.store.Reader, raw, expectedUser, chronotime.Now())
}

func validateInteractiveSession(ctx context.Context, reader interactiveSessionReader, raw, expectedUser string, now chronotime.Time) error {
	if ctx == nil || reader == nil || raw == "" || expectedUser == "" {
		return unauthorized()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var user, kind, expiry, lastSeen, userCreated string
	var disabled, revoked int64
	var acting, session, role, mcp, email sql.NullString
	var verified, maxEnd sql.NullInt64
	err := reader.QueryRowContext(ctx, `SELECT a.user_id,a.kind,a.expires_at,a.last_seen_at,u.created_at,u.disabled,a.revoked,a.acting_as_user_id,a.session_scope,a.scope_role,a.mcp_scope,a.recipient_email,a.verified_at,a.max_expires_at FROM auth_sessions a JOIN users u ON u.id=a.user_id WHERE a.token_hash=?`, rbac.TokenHash(raw)).Scan(&user, &kind, &expiry, &lastSeen, &userCreated, &disabled, &revoked, &acting, &session, &role, &mcp, &email, &verified, &maxEnd)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return unauthorized()
	}
	if user != expectedUser || kind != "session" || disabled != 0 || revoked != 0 || acting.Valid || session.Valid || role.Valid || mcp.Valid || email.Valid || verified.Valid || maxEnd.Valid {
		return unauthorized()
	}
	expires, err := parseStamp(expiry)
	if err != nil || !expires.After(now) {
		return unauthorized()
	}
	// Authenticate also parses these fields. Qualification retains those checks
	// while omitting the source's ordinary runtime touch/slide operation.
	if _, err := parseStamp(lastSeen); err != nil {
		return unauthorized()
	}
	if _, err := parseStamp(userCreated); err != nil {
		return unauthorized()
	}
	return ctx.Err()
}
