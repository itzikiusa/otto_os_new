package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/rbac"
	"time"
)

func jsonStrings(v []string) (string, error) {
	if v == nil {
		v = []string{}
	}
	b, e := json.Marshal(v)
	return string(b), internal("serialize session ids", e)
}
func decodeScope(v sql.NullString) (MCPScope, bool) {
	var s MCPScope
	if !v.Valid || json.Unmarshal([]byte(v.String), &s) != nil {
		return s, false
	}
	return s, true
}
func (r *Repo) IssueAPIToken(ctx context.Context, user string, label *string) (string, APITokenInfo, error) {
	return r.issueAPI(ctx, user, label, nil)
}
func (r *Repo) IssueSessionAPIToken(ctx context.Context, user, session string) (string, APITokenInfo, error) {
	return r.IssueSessionAPITokenLabeled(ctx, user, session, "otto-mcp:"+session)
}
func (r *Repo) IssueSessionAPITokenLabeled(ctx context.Context, user, session, label string) (string, APITokenInfo, error) {
	var exists bool
	e := r.store.Reader.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND created_by=?)", session, user).Scan(&exists)
	if e != nil {
		return "", APITokenInfo{}, internal("issue session token", e)
	}
	if !exists {
		return "", APITokenInfo{}, unauthorized()
	}
	return r.issueAPI(ctx, user, &label, &session)
}
func (r *Repo) issueAPI(ctx context.Context, user string, label, session *string) (string, APITokenInfo, error) {
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", APITokenInfo{}, e
	}
	now := chronotime.Now()
	out := APITokenInfo{ID: core.NewID(), Label: cloneString(label), TokenPrefix: raw[:12], CreatedAt: now, LastSeenAt: now, ExpiresAt: addDays(now, rbac.APITokenTTLDays), SessionID: cloneString(session)}
	if session != nil {
		v := true
		out.SessionExists = &v
	}
	_, e = r.write(ctx, "issue api token", `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,label,token_prefix,session_scope) VALUES(?,?,?,?,?,?,'api',?,?,?)`, out.ID, user, rbac.TokenHash(raw), stamp(now), stamp(out.ExpiresAt), stamp(now), label, out.TokenPrefix, session)
	if e != nil {
		return "", APITokenInfo{}, e
	}
	return raw, out, nil
}
func (r *Repo) ListAPITokens(ctx context.Context, user string) ([]APITokenInfo, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT a.id,a.label,a.token_prefix,a.created_at,a.last_seen_at,a.expires_at,a.session_scope,EXISTS(SELECT 1 FROM sessions s WHERE s.created_by=a.user_id AND s.id=COALESCE(a.session_scope,substr(a.label,10))) FROM auth_sessions a WHERE a.user_id=? AND a.kind='api' ORDER BY a.created_at DESC`, user)
	if e != nil {
		return nil, internal("list api tokens", e)
	}
	defer rows.Close()
	out := make([]APITokenInfo, 0)
	for rows.Next() {
		var info APITokenInfo
		var label, session sql.NullString
		var created, seen, expires string
		var exists bool
		if e = rows.Scan(&info.ID, &label, &info.TokenPrefix, &created, &seen, &expires, &session, &exists); e != nil {
			return nil, internal("list api tokens", e)
		}
		info.Label = optional(label)
		info.SessionID = optional(session)
		if info.SessionID == nil && label.Valid {
			info.LegacySessionID = legacySessionLabel(label.String)
		}
		if info.SessionID != nil || info.LegacySessionID != nil {
			v := exists
			info.SessionExists = &v
		}
		if info.CreatedAt, e = parseStamp(created); e != nil {
			return nil, e
		}
		if info.LastSeenAt, e = parseStamp(seen); e != nil {
			return nil, e
		}
		if info.ExpiresAt, e = parseStamp(expires); e != nil {
			return nil, e
		}
		out = append(out, info)
	}
	return out, internal("list api tokens", rows.Err())
}
func (r *Repo) RevokeAPIToken(ctx context.Context, user, id string) (bool, error) {
	var hash string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT token_hash FROM auth_sessions WHERE id=? AND user_id=? AND kind='api'", id, user).Scan(&hash)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return false, internal("revoke api token lookup", e)
	}
	n, e := r.write(ctx, "revoke api token", "DELETE FROM auth_sessions WHERE id=? AND user_id=? AND kind='api'", id, user)
	if e == nil && n > 0 {
		if hash != "" {
			EvictEverywhere(hash)
		}
		SignalRevocation()
	}
	return n > 0, e
}

// IssueImpersonationToken is the compatibility bridge for ordinary Go durations.
func (r *Repo) IssueImpersonationToken(ctx context.Context, user, target string, ttl time.Duration) (string, error) {
	return r.IssueImpersonationTokenDelta(ctx, user, target, chronotime.DeltaFromDuration(ttl))
}

// IssueImpersonationTokenDelta accepts the complete source TimeDelta range.
// As in source DateTime + Duration, calendar overflow panics before any write.
func (r *Repo) IssueImpersonationTokenDelta(ctx context.Context, user, target string, ttl chronotime.Delta) (string, error) {
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", e
	}
	now := chronotime.Now()
	expires, e := now.CheckedAdd(ttl)
	if e != nil {
		panic(e)
	}
	_, e = r.write(ctx, "issue impersonation token", `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,token_prefix,acting_as_user_id) VALUES(?,?,?,?,?,?,'impersonation',?,?)`, core.NewID(), user, rbac.TokenHash(raw), stamp(now), stamp(expires), stamp(now), raw[:12], target)
	if e != nil {
		return "", e
	}
	return raw, nil
}
func (r *Repo) IssueMCPToken(ctx context.Context, user string, label *string) (string, error) {
	raw, _, e := r.IssueMCPTokenWithScope(ctx, user, label, UnrestrictedMCPScope())
	return raw, e
}
func insertMCP(ctx context.Context, tx *sql.Tx, user string, label *string, scope MCPScope) (string, MCPTokenInfo, error) {
	var username string
	e := tx.QueryRowContext(ctx, "SELECT username FROM users WHERE id=?", user).Scan(&username)
	if errors.Is(e, sql.ErrNoRows) {
		return "", MCPTokenInfo{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("unknown user '%s'", user)}
	}
	if e != nil {
		return "", MCPTokenInfo{}, internal("issue mcp token (user)", e)
	}
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", MCPTokenInfo{}, e
	}
	now := chronotime.Now()
	info := MCPTokenInfo{ID: core.NewID(), UserID: user, Username: username, Label: cloneString(label), TokenPrefix: raw[:12], Scope: cloneScope(scope), CreatedAt: now, LastSeenAt: now, ExpiresAt: addDays(now, rbac.APITokenTTLDays)}
	encoded, e := json.Marshal(scope)
	if e != nil {
		return "", MCPTokenInfo{}, internal("serialize mcp scope", e)
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,label,token_prefix,mcp_scope) VALUES(?,?,?,?,?,?,'mcp',?,?,?)`, info.ID, user, rbac.TokenHash(raw), stamp(now), stamp(info.ExpiresAt), stamp(now), label, raw[:12], string(encoded))
	if e != nil {
		return "", MCPTokenInfo{}, internal("issue mcp token", e)
	}
	return raw, info, nil
}
func (r *Repo) IssueMCPTokenWithScope(ctx context.Context, user string, label *string, scope MCPScope) (string, MCPTokenInfo, error) {
	var raw string
	var info MCPTokenInfo
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error { var e error; raw, info, e = insertMCP(ctx, tx, user, label, scope); return e })
	if e != nil {
		return "", MCPTokenInfo{}, transactionError("issue mcp token", e)
	}
	return raw, info, nil
}
func (r *Repo) ListMCPTokens(ctx context.Context) ([]MCPTokenInfo, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT a.id,a.user_id,a.label,a.token_prefix,a.mcp_scope,a.created_at,a.last_seen_at,a.expires_at,u.username FROM auth_sessions a JOIN users u ON u.id=a.user_id WHERE a.kind='mcp' ORDER BY a.created_at DESC`)
	if e != nil {
		return nil, internal("list mcp tokens", e)
	}
	defer rows.Close()
	out := make([]MCPTokenInfo, 0)
	for rows.Next() {
		var v MCPTokenInfo
		var label, rawScope sql.NullString
		var created, seen, expires string
		if e = rows.Scan(&v.ID, &v.UserID, &label, &v.TokenPrefix, &rawScope, &created, &seen, &expires, &v.Username); e != nil {
			return nil, internal("list mcp tokens", e)
		}
		v.Label = optional(label)
		var ok bool
		v.Scope, ok = decodeScope(rawScope)
		if !ok {
			v.Scope = UnrestrictedMCPScope()
		}
		if v.CreatedAt, e = parseStamp(created); e != nil {
			return nil, e
		}
		if v.LastSeenAt, e = parseStamp(seen); e != nil {
			return nil, e
		}
		if v.ExpiresAt, e = parseStamp(expires); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, internal("list mcp tokens", rows.Err())
}
func (r *Repo) MCPTokenOwner(ctx context.Context, id string) (*string, error) {
	var user string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT user_id FROM auth_sessions WHERE id=? AND kind='mcp'", id).Scan(&user)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, internal("mcp token owner", e)
	}
	return &user, nil
}
func (r *Repo) RevokeMCPTokenByID(ctx context.Context, id string) (bool, error) {
	owner, e := r.MCPTokenOwner(ctx, id)
	if e != nil {
		return false, e
	}
	n, e := r.write(ctx, "revoke mcp token", "DELETE FROM auth_sessions WHERE id=? AND kind='mcp'", id)
	if e == nil {
		if owner != nil {
			r.evictUser(*owner)
		}
		SignalRevocation()
	}
	return n > 0, e
}
func (r *Repo) RotateMCPToken(ctx context.Context, id string) (*RotatedMCPToken, error) {
	var out *RotatedMCPToken
	var oldHash, user string
	e := r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		var label, rawScope sql.NullString
		e := tx.QueryRowContext(ctx, `DELETE FROM auth_sessions WHERE id=? AND kind='mcp' RETURNING user_id,label,mcp_scope,token_hash`, id).Scan(&user, &label, &rawScope, &oldHash)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return internal("rotate mcp token (delete old)", e)
		}
		scope, ok := decodeScope(rawScope)
		if !ok {
			scope = UnrestrictedMCPScope()
		}
		raw, info, e := insertMCP(ctx, tx, user, optional(label), scope)
		if e != nil {
			return e
		}
		out = &RotatedMCPToken{raw, info}
		return nil
	})
	if e != nil {
		return nil, transactionError("rotate mcp token", e)
	}
	if out != nil {
		EvictEverywhere(oldHash)
		r.evictUser(user)
		SignalRevocation()
	}
	return out, nil
}
func (r *Repo) RevokeMCPTokens(ctx context.Context, user string) (int64, error) {
	n, e := r.write(ctx, "revoke mcp tokens", "DELETE FROM auth_sessions WHERE user_id=? AND kind='mcp' AND label=?", user, LegacyOttoMCPServerLabel)
	if e == nil {
		r.evictUser(user)
	}
	return n, e
}
func (r *Repo) MCPTokenPrefix(ctx context.Context, user string) (*string, error) {
	var prefix string
	e := r.store.Reader.QueryRowContext(ctx, `SELECT token_prefix FROM auth_sessions WHERE user_id=? AND kind='mcp' AND label=? ORDER BY created_at DESC LIMIT 1`, user, LegacyOttoMCPServerLabel).Scan(&prefix)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, internal("mcp token prefix", e)
	}
	return &prefix, nil
}
func (r *Repo) IssueVaultReviewerToken(ctx context.Context, user string, label *string, session, workspace string) (string, string, error) {
	tools := []string{"vault_list", "vault_dir", "vault_read", "vault_search", "vault_backlinks", "vault_tags", "vault_graph", "vault_okf_validate"}
	scope := MCPScope{Tools: &tools, WorkspaceID: &workspace}
	encoded, e := json.Marshal(scope)
	if e != nil {
		return "", "", internal("serialize reviewer scope", e)
	}
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", "", e
	}
	id := core.NewID()
	now := chronotime.Now()
	_, e = r.write(ctx, "issue vault reviewer token", `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,label,token_prefix,mcp_scope,session_scope) VALUES(?,?,?,?,?,?,'agent_mcp',?,?,?,?)`, id, user, rbac.TokenHash(raw), stamp(now), stamp(addDays(now, rbac.SessionTokenTTLDays)), stamp(now), label, raw[:12], string(encoded), session)
	if e != nil {
		return "", "", e
	}
	return raw, id, nil
}
func (r *Repo) RevokeVaultReviewerToken(ctx context.Context, user, id string) (bool, error) {
	var hash string
	e := r.store.Reader.QueryRowContext(ctx, "SELECT token_hash FROM auth_sessions WHERE id=? AND user_id=? AND kind='agent_mcp'", id, user).Scan(&hash)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return false, internal("revoke vault reviewer token lookup", e)
	}
	n, e := r.write(ctx, "revoke vault reviewer token", "DELETE FROM auth_sessions WHERE id=? AND user_id=? AND kind='agent_mcp'", id, user)
	if e == nil && hash != "" {
		EvictEverywhere(hash)
	}
	return n > 0, e
}
