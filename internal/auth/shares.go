package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/rbac"
	"time"
)

func GenerateOTP() (string, error) {
	const bound uint32 = (^uint32(0) / 1000000) * 1000000
	for {
		var b [4]byte
		if _, e := rand.Read(b[:]); e != nil {
			return "", internal("generate otp", e)
		}
		n := binary.LittleEndian.Uint32(b[:])
		if n < bound {
			return fmt.Sprintf("%06d", n%1000000), nil
		}
	}
}
func (r *Repo) IssueShareToken(ctx context.Context, user, session string, role Role, ttlSeconds int64, label *string) (string, ShareInfo, error) {
	if role == Admin {
		return "", ShareInfo{}, core.Error{Kind: core.Forbidden, Detail: "a share link cannot grant Admin role"}
	}
	ttlSeconds = rbac.ClampShareTokenTTL(ttlSeconds)
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", ShareInfo{}, e
	}
	now := chronotime.Now()
	info := ShareInfo{ID: core.NewID(), SessionID: session, Role: role, TokenPrefix: raw[:12], Label: cloneString(label), CreatedAt: now, ExpiresAt: addTime(now, time.Duration(ttlSeconds)*time.Second)}
	_, e = r.write(ctx, "issue share token", `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,label,token_prefix,session_scope,scope_role,revoked) VALUES(?,?,?,?,?,?,'share',?,?,?,?,0)`, info.ID, user, rbac.TokenHash(raw), stamp(now), stamp(info.ExpiresAt), stamp(now), label, info.TokenPrefix, session, string(role))
	if e != nil {
		return "", ShareInfo{}, e
	}
	return raw, info, nil
}
func (r *Repo) IssueShareOTPToken(ctx context.Context, user, session string, role Role, durationSeconds int64, label *string, recipient string) (string, string, ShareInfo, error) {
	if role == Admin {
		return "", "", ShareInfo{}, core.Error{Kind: core.Forbidden, Detail: "a share link cannot grant Admin role"}
	}
	window := max(rbac.ShareTokenTTLMinSeconds, min(durationSeconds, rbac.ShareOTPWindowMaxSeconds))
	raw, e := rbac.GenerateToken()
	if e != nil {
		return "", "", ShareInfo{}, e
	}
	otp, e := GenerateOTP()
	if e != nil {
		return "", "", ShareInfo{}, e
	}
	now := chronotime.Now()
	info := ShareInfo{ID: core.NewID(), SessionID: session, Role: role, TokenPrefix: raw[:12], Label: cloneString(label), CreatedAt: now, ExpiresAt: addTime(now, time.Duration(window)*time.Second)}
	hash, e := rbac.HashPassword(otp)
	if e != nil {
		return "", "", ShareInfo{}, e
	}
	_, e = r.write(ctx, "issue share otp token", `INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at,kind,label,token_prefix,session_scope,scope_role,revoked,recipient_email,otp_hash,otp_expires_at,verified_at,max_expires_at) VALUES(?,?,?,?,?,?,'share',?,?,?,?,0,?,?,?,NULL,?)`, info.ID, user, rbac.TokenHash(raw), stamp(now), stamp(info.ExpiresAt), stamp(now), label, info.TokenPrefix, session, string(role), recipient, hash, now.Unix()+rbac.ShareOTPTTLSeconds, info.ExpiresAt.Unix())
	if e != nil {
		return "", "", ShareInfo{}, e
	}
	return raw, otp, info, nil
}
func (r *Repo) VerifyShareOTP(ctx context.Context, token, otp string) (bool, error) {
	v, e := r.VerifyShareOTPOutcome(ctx, token, otp)
	return v == OTPVerified, e
}
func (r *Repo) VerifyShareOTPOutcome(ctx context.Context, token, otp string) (ShareOTPOutcome, error) {
	hash := rbac.TokenHash(token)
	var stored, recipient sql.NullString
	var expires sql.NullInt64
	var revoked int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT otp_hash,otp_expires_at,revoked,recipient_email FROM auth_sessions WHERE token_hash=? AND kind='share'`, hash).Scan(&stored, &expires, &revoked, &recipient)
	if errors.Is(e, sql.ErrNoRows) {
		return OTPRejected, nil
	}
	if e != nil {
		return OTPRejected, internal("verify share otp lookup", e)
	}
	now := chronotime.Now().Unix()
	if revoked != 0 || !recipient.Valid || !stored.Valid || !expires.Valid || expires.Int64 <= now {
		return OTPRejected, nil
	}
	matched, e := rbac.VerifyPasswordBounded(ctx, otp, stored.String)
	if errors.Is(e, rbac.ErrVerifySaturated) {
		return OTPBusy, nil
	}
	if ctx.Err() != nil {
		return OTPRejected, ctx.Err()
	}
	if e != nil {
		matched = false
	}
	if !matched {
		var burned sql.NullBool
		e = r.store.WithWrite(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `UPDATE auth_sessions SET otp_failures=otp_failures+1,otp_hash=CASE WHEN otp_failures+1>=? THEN NULL ELSE otp_hash END WHERE token_hash=? AND kind='share' AND otp_hash=? RETURNING otp_hash IS NULL`, rbac.ShareOTPMaxFailures, hash, stored.String).Scan(&burned)
		})
		if errors.Is(e, sql.ErrNoRows) {
			return OTPRejected, nil
		}
		if e != nil {
			return OTPRejected, internal("verify share otp miss", e)
		}
		if burned.Valid && burned.Bool {
			return OTPBurned, nil
		}
		return OTPRejected, nil
	}
	n, e := r.write(ctx, "verify share otp update", `UPDATE auth_sessions SET verified_at=?,otp_hash=NULL,otp_failures=0 WHERE token_hash=? AND kind='share' AND otp_hash=?`, now, hash, stored.String)
	if e != nil {
		return OTPRejected, e
	}
	if n > 0 {
		return OTPVerified, nil
	}
	return OTPRejected, nil
}

type extendableShare struct {
	id, user, created, expires string
	recipient                  sql.NullString
	revoked                    int64
	verified, maxEnd           sql.NullInt64
}

func (r *Repo) loadExtendable(ctx context.Context, token, op string) (*extendableShare, error) {
	var s extendableShare
	e := r.store.Reader.QueryRowContext(ctx, `SELECT id,user_id,recipient_email,revoked,created_at,expires_at,verified_at,max_expires_at FROM auth_sessions WHERE token_hash=? AND kind='share'`, rbac.TokenHash(token)).Scan(&s.id, &s.user, &s.recipient, &s.revoked, &s.created, &s.expires, &s.verified, &s.maxEnd)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, internal(op, e)
	}
	if s.revoked != 0 || !s.recipient.Valid {
		return nil, nil
	}
	return &s, nil
}
func checkExtendable(s *extendableShare) error {
	created, e := parseStamp(s.created)
	if e != nil {
		return e
	}
	now := chronotime.Now()
	if !now.Before(addTime(created, time.Duration(rbac.ShareOTPAbsoluteMaxSeconds)*time.Second)) {
		return core.Error{Kind: core.Forbidden, Detail: "this share link reached its 7-day lifetime; ask the owner for a new link"}
	}
	if s.verified.Valid && s.maxEnd.Valid && s.maxEnd.Int64 > now.Unix() {
		return core.Error{Kind: core.Conflict, Detail: "this share is verified and still open; it can be extended once its window lapses"}
	}
	return nil
}
func (r *Repo) ExtendableShareID(ctx context.Context, token string) (*string, error) {
	s, e := r.loadExtendable(ctx, token, "extendable share lookup")
	if e != nil || s == nil {
		return nil, e
	}
	if e = checkExtendable(s); e != nil {
		return nil, e
	}
	return &s.id, nil
}
func (r *Repo) ExtendShareOTP(ctx context.Context, token string) (*ExtendedShareOTP, error) {
	s, e := r.loadExtendable(ctx, token, "extend share otp lookup")
	if e != nil || s == nil {
		return nil, e
	}
	created, e := parseStamp(s.created)
	if e != nil {
		return nil, e
	}
	previous, e := parseStamp(s.expires)
	if e != nil {
		return nil, e
	}
	window := max(rbac.ShareTokenTTLMinSeconds, min(previous.Sub(created).NumSeconds(), rbac.ShareOTPWindowMaxSeconds))
	now := chronotime.Now()
	if e = checkExtendable(s); e != nil {
		return nil, e
	}
	hardEnd := addTime(created, time.Duration(rbac.ShareOTPAbsoluteMaxSeconds)*time.Second)
	expires := addTime(now, time.Duration(window)*time.Second)
	if expires.After(hardEnd) {
		expires = hardEnd
	}
	otp, e := GenerateOTP()
	if e != nil {
		return nil, e
	}
	otpHash, e := rbac.HashPassword(otp)
	if e != nil {
		return nil, e
	}
	n, e := r.write(ctx, "extend share otp update", `UPDATE auth_sessions SET otp_hash=?,otp_expires_at=?,verified_at=NULL,otp_failures=0,max_expires_at=?,expires_at=? WHERE token_hash=? AND kind='share' AND revoked=0 AND recipient_email IS NOT NULL`, otpHash, now.Unix()+rbac.ShareOTPTTLSeconds, expires.Unix(), stamp(expires), rbac.TokenHash(token))
	if e != nil || n == 0 {
		return nil, e
	}
	return &ExtendedShareOTP{OTP: otp, RecipientEmail: s.recipient.String, OwnerID: s.user}, nil
}
func (r *Repo) ListSharesForSession(ctx context.Context, session string) ([]ShareInfo, error) {
	return r.listShares(ctx, "list shares for session", "session_scope", session, false)
}
func (r *Repo) ListSharesForUser(ctx context.Context, user string) ([]ShareInfo, error) {
	return r.listShares(ctx, "list shares for user", "user_id", user, true)
}
func (r *Repo) listShares(ctx context.Context, op, selector, id string, limit bool) ([]ShareInfo, error) {
	now := chronotime.Now()
	q := `SELECT id,session_scope,scope_role,token_prefix,label,created_at,expires_at FROM auth_sessions WHERE kind='share' AND revoked=0 AND ` + selector + `=? AND (expires_at > ? OR (recipient_email IS NOT NULL AND created_at > ?)) ORDER BY created_at DESC`
	if limit {
		q += " LIMIT 500"
	}
	rows, e := r.store.Reader.QueryContext(ctx, q, id, stamp(now), stamp(addTime(now, -time.Duration(rbac.ShareOTPAbsoluteMaxSeconds)*time.Second)))
	if e != nil {
		return nil, internal(op, e)
	}
	defer rows.Close()
	out := make([]ShareInfo, 0)
	for rows.Next() {
		var v ShareInfo
		var label sql.NullString
		var created, expires string
		if e = rows.Scan(&v.ID, &v.SessionID, &v.Role, &v.TokenPrefix, &label, &created, &expires); e != nil {
			return nil, internal(op, e)
		}
		if !validRole(v.Role) {
			return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad scope_role '%s'", v.Role)}
		}
		v.Label = optional(label)
		if v.CreatedAt, e = parseStamp(created); e != nil {
			return nil, e
		}
		if v.ExpiresAt, e = parseStamp(expires); e != nil {
			return nil, e
		}
		v.Dormant = !v.ExpiresAt.After(now)
		out = append(out, v)
	}
	return out, internal(op, rows.Err())
}
func (r *Repo) RevokeShare(ctx context.Context, user, id string) error {
	_, e := r.write(ctx, "revoke share", `UPDATE auth_sessions SET revoked=1 WHERE id=? AND user_id=? AND kind='share'`, id, user)
	return e
}
func (r *Repo) RevokeAllSharesForUser(ctx context.Context, user string) ([]string, error) {
	rows, e := r.store.Reader.QueryContext(ctx, `SELECT DISTINCT session_scope FROM auth_sessions WHERE user_id=? AND kind='share' AND revoked=0`, user)
	if e != nil {
		return nil, internal("list user shares", e)
	}
	ids := make([]string, 0)
	for rows.Next() {
		var sid sql.NullString
		if e = rows.Scan(&sid); e != nil {
			rows.Close()
			return nil, internal("list user shares", e)
		}
		if sid.Valid {
			ids = append(ids, sid.String)
		}
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, internal("list user shares", e)
	}
	_, e = r.write(ctx, "revoke all shares", `UPDATE auth_sessions SET revoked=1 WHERE user_id=? AND kind='share' AND revoked=0`, user)
	return ids, e
}
func (r *Repo) ShareSessionID(ctx context.Context, user, id string) (*string, error) {
	var sid sql.NullString
	e := r.store.Reader.QueryRowContext(ctx, `SELECT session_scope FROM auth_sessions WHERE id=? AND user_id=? AND kind='share'`, id, user).Scan(&sid)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, internal("share_session_id", e)
	}
	return optional(sid), nil
}
