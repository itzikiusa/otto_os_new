package auth

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/rbac"
	"otto/internal/state"
	"sync/atomic"
	"time"
)

const LegacyOttoMCPServerLabel = "otto-mcp-server"

var revocations atomic.Uint64

func RevocationGeneration() uint64 { return revocations.Load() }
func SignalRevocation()            { revocations.Add(1) }

type Repo struct {
	store *state.Store
	cache *Cache
}

func New(s *state.Store) *Repo                 { return &Repo{store: s} }
func WithCache(s *state.Store, c *Cache) *Repo { return &Repo{store: s, cache: c} }
func internal(op string, e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: op + ": " + e.Error()}
}

// Transaction setup/commit failures are infrastructure errors; preserve domain
// errors deliberately produced inside a transaction (for example unknown user).
func transactionError(op string, e error) error {
	if e == nil {
		return nil
	}
	var domain core.Error
	if errors.As(e, &domain) {
		return e
	}
	return internal(op, e)
}
func unauthorized() error { return core.Error{Kind: core.Unauthorized} }

// Source operators panic on checked arithmetic overflow; actual daemon clock
// additions are bounded lifetimes. No conversion through time.Time is used.
func addTime(t chronotime.Time, d time.Duration) chronotime.Time {
	v, e := t.CheckedAdd(chronotime.DeltaFromDuration(d))
	if e != nil {
		panic(e)
	}
	return v
}
func addDays(t chronotime.Time, days int64) chronotime.Time {
	d, e := chronotime.DeltaDays(days)
	if e != nil {
		panic(e)
	}
	v, e := t.CheckedAdd(d)
	if e != nil {
		panic(e)
	}
	return v
}
func stamp(t chronotime.Time) string               { return t.RFC3339() }
func parseStamp(s string) (chronotime.Time, error) { return rbac.ParseTokenTimestamp(s) }
func optional(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}
func (r *Repo) evictUser(user string) {
	if r.cache != nil {
		r.cache.EvictUser(user)
	}
	EvictUserEverywhere(user)
}
func (r *Repo) write(ctx context.Context, op, q string, args ...any) (int64, error) {
	var count int64
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, q, args...)
		if e != nil {
			return e
		}
		count, e = res.RowsAffected()
		return e
	})
	return count, internal(op, e)
}
func (r *Repo) writeHashes(ctx context.Context, op, q string, args ...any) ([]string, error) {
	out := make([]string, 0)
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, q, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var h string
			if e = rows.Scan(&h); e != nil {
				return e
			}
			out = append(out, h)
		}
		return rows.Err()
	})
	if e != nil {
		return nil, internal(op, e)
	}
	for _, h := range out {
		EvictEverywhere(h)
	}
	return out, nil
}
func (r *Repo) Issue(ctx context.Context, user string) (string, error) {
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", e
	}
	now := chronotime.Now()
	_, e = r.write(ctx, "issue token", `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at) VALUES(?,?,?,?,?,?)`, core.NewID(), user, rbac.TokenHash(raw), stamp(now), stamp(addDays(now, rbac.SessionTokenTTLDays)), stamp(now))
	if e != nil {
		return "", e
	}
	return raw, nil
}
func (r *Repo) Authenticate(ctx context.Context, raw string) (Context, error) {
	hash := rbac.TokenHash(raw)
	generation := uint64(0)
	if r.cache != nil {
		if c := r.cache.Get(hash); c != nil {
			return *c, nil
		}
		generation = r.cache.Generation()
	}
	var expiry, lastSeen, kind, created string
	var acting, session, role, email, mcp sql.NullString
	var verified, maxEnd sql.NullInt64
	var revoked, root, disabled int64
	var user identity.User
	e := r.store.Reader.QueryRowContext(ctx, `SELECT a.expires_at,a.last_seen_at,a.kind,a.acting_as_user_id,a.session_scope,a.scope_role,a.revoked,a.recipient_email,a.verified_at,a.max_expires_at,a.mcp_scope,u.id,u.username,u.display_name,u.is_root,u.disabled,u.created_at FROM auth_sessions a JOIN users u ON u.id=a.user_id WHERE a.token_hash=?`, hash).Scan(&expiry, &lastSeen, &kind, &acting, &session, &role, &revoked, &email, &verified, &maxEnd, &mcp, &user.ID, &user.Username, &user.DisplayName, &root, &disabled, &created)
	if errors.Is(e, sql.ErrNoRows) {
		return Context{}, unauthorized()
	}
	if e != nil {
		return Context{}, internal("authenticate", e)
	}
	now := chronotime.Now()
	expires, e := parseStamp(expiry)
	if e != nil {
		return Context{}, e
	}
	if !expires.After(now) || disabled != 0 || revoked != 0 {
		return Context{}, unauthorized()
	}
	var managed *string
	if (kind == "api" || kind == "agent_mcp") && session.Valid && session.String != "" {
		managed = &session.String
		var exists bool
		e = r.store.Reader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND created_by=?)", *managed, user.ID).Scan(&exists)
		if e != nil {
			return Context{}, internal("managed token session", e)
		}
		if !exists {
			return Context{}, unauthorized()
		}
	}
	seen, e := parseStamp(lastSeen)
	if e != nil {
		return Context{}, e
	}
	touch := rbac.TokenTouch(kind, seen, expires, now)
	if touch.Touch {
		if !touch.ExpiresAt.Equal(expires) {
			_, e = r.write(ctx, "touch token", "UPDATE auth_sessions SET last_seen_at=?,expires_at=? WHERE token_hash=?", stamp(now), stamp(touch.ExpiresAt), hash)
		} else {
			_, e = r.write(ctx, "touch token", "UPDATE auth_sessions SET last_seen_at=? WHERE token_hash=?", stamp(now), hash)
		}
		if e != nil {
			return Context{}, e
		}
	}
	user.IsRoot = root != 0
	user.CreatedAt, e = parseStamp(created)
	if e != nil {
		return Context{}, e
	}
	out := Context{RealUser: user, EffectiveUser: user}
	if kind == "impersonation" {
		if !acting.Valid {
			return Context{}, unauthorized()
		}
		target, e := identity.New(r.store).Get(ctx, acting.String)
		if e != nil {
			var ce core.Error
			if errors.As(e, &ce) && ce.Kind == core.NotFound {
				return Context{}, unauthorized()
			}
			return Context{}, e
		}
		if target.Disabled {
			return Context{}, unauthorized()
		}
		out.EffectiveUser = target
		return out, nil
	}
	if kind == "share" {
		if !session.Valid || !role.Valid || !validRole(Role(role.String)) {
			return Context{}, unauthorized()
		}
		out.RealUser.IsRoot = false
		out.EffectiveUser.IsRoot = false
		out.Scope = &SessionScope{SessionID: session.String, Role: Role(role.String), OTPPending: email.Valid && (!verified.Valid || !maxEnd.Valid || maxEnd.Int64 <= now.Unix())}
		return out, nil
	}
	out.MCPInternal = kind == "agent_mcp"
	out.MCPOnly = kind == "mcp" || out.MCPInternal
	if out.MCPOnly {
		scope, ok := decodeScope(mcp)
		if !ok {
			if out.MCPInternal {
				return Context{}, unauthorized()
			}
			scope = UnrestrictedMCPScope()
		}
		out.MCPScope = &scope
	}
	if out.MCPInternal {
		if !session.Valid || session.String == "" {
			return Context{}, unauthorized()
		}
		out.MCPSessionID = &session.String
	}
	out.ManagedSessionID = managed
	if out.ManagedSessionID == nil {
		out.ManagedSessionID = cloneString(out.MCPSessionID)
	}
	if r.cache != nil && managed == nil {
		r.cache.InsertIfCurrent(generation, hash, user.ID, out)
	}
	return out, nil
}
func (r *Repo) Revoke(ctx context.Context, raw string) error {
	hash := rbac.TokenHash(raw)
	_, e := r.write(ctx, "revoke token", "DELETE FROM auth_sessions WHERE token_hash=?", hash)
	if e == nil {
		EvictEverywhere(hash)
		SignalRevocation()
	}
	return e
}
func (r *Repo) RevokeAllForUser(ctx context.Context, user string) (int64, error) {
	n, e := r.write(ctx, "revoke all for user", "DELETE FROM auth_sessions WHERE user_id=?", user)
	if e == nil {
		r.evictUser(user)
		SignalRevocation()
	}
	return n, e
}
func (r *Repo) PurgeExpired(ctx context.Context, graceDays int64) (int64, error) {
	if graceDays < 0 {
		graceDays = 0
	}
	cut := stamp(addDays(chronotime.Now(), -graceDays))
	var total int64
	for {
		h, e := r.writeHashes(ctx, "purge expired tokens", `DELETE FROM auth_sessions WHERE rowid IN (SELECT rowid FROM auth_sessions WHERE kind IN ('session','api','agent_mcp','impersonation') AND expires_at < ? LIMIT 500) RETURNING token_hash`, cut)
		if e != nil {
			return total, e
		}
		total += int64(len(h))
		if len(h) < 500 {
			return total, nil
		}
	}
}
func legacySessionLabel(label string) *string {
	const prefix = "otto-mcp:"
	if len(label) != len(prefix)+26 || label[:len(prefix)] != prefix {
		return nil
	}
	id := label[len(prefix):]
	if id[0] > '7' {
		return nil
	}
	for _, c := range []byte(id) {
		found := false
		for _, v := range []byte("0123456789ABCDEFGHJKMNPQRSTVWXYZ") {
			if c == v {
				found = true
				break
			}
		}
		if !found {
			return nil
		}
	}
	return &id
}
func (r *Repo) ExpireManagedSessionTokens(ctx context.Context) (int64, error) {
	return r.ExpireManagedSessionTokensExcept(ctx, nil)
}
func (r *Repo) ExpireManagedSessionTokensExcept(ctx context.Context, keep []string) (int64, error) {
	encoded, e := jsonStrings(keep)
	if e != nil {
		return 0, e
	}
	h, e := r.writeHashes(ctx, "expire managed session tokens", `UPDATE auth_sessions SET revoked=1,expires_at=? WHERE session_scope IS NOT NULL AND kind IN ('api','agent_mcp') AND revoked=0 AND session_scope NOT IN (SELECT value FROM json_each(?)) RETURNING token_hash`, stamp(chronotime.Now()), encoded)
	return int64(len(h)), e
}
func (r *Repo) ExpireLegacySessionLabelTokens(ctx context.Context, cutover chronotime.Time) (int64, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT a.id,a.label,a.token_hash,a.user_id,s.created_by FROM auth_sessions a LEFT JOIN sessions s ON s.id=substr(a.label,10) WHERE a.kind='api' AND a.session_scope IS NULL AND a.revoked=0 AND a.label LIKE 'otto-mcp:%' AND a.created_at < ?`, stamp(cutover))
	if e != nil {
		return 0, internal("list legacy session tokens", e)
	}
	type staleToken struct{ id, hash string }
	var stale []staleToken
	for rows.Next() {
		var id, h, owner string
		var label, sessionOwner sql.NullString
		if e = rows.Scan(&id, &label, &h, &owner, &sessionOwner); e != nil {
			rows.Close()
			return 0, internal("list legacy session tokens", e)
		}
		if label.Valid && legacySessionLabel(label.String) != nil && (!sessionOwner.Valid || sessionOwner.String == owner) {
			stale = append(stale, staleToken{id, h})
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return 0, internal("list legacy session tokens", e)
	}
	if len(stale) == 0 {
		return 0, nil
	}
	e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		now := stamp(chronotime.Now())
		for _, x := range stale {
			if _, e := tx.ExecContext(ctx, "UPDATE auth_sessions SET revoked=1,expires_at=? WHERE id=?", now, x.id); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		return 0, internal("expire legacy session tokens", e)
	}
	for _, x := range stale {
		EvictEverywhere(x.hash)
	}
	return int64(len(stale)), nil
}
func (r *Repo) RevokeSessionTokens(ctx context.Context, owner, session string) (int64, error) {
	h, e := r.writeHashes(ctx, "revoke session tokens", `DELETE FROM auth_sessions WHERE user_id=? AND session_scope=? AND kind IN ('api','agent_mcp') RETURNING token_hash`, owner, session)
	if e == nil {
		SignalRevocation()
	}
	return int64(len(h)), e
}
func (r *Repo) CountActiveAPITokens(ctx context.Context) (int64, error) {
	var n int64
	e := r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM auth_sessions WHERE kind='api' AND expires_at > ?", stamp(chronotime.Now())).Scan(&n)
	return n, internal("count active api tokens", e)
}
