package rbac

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"otto/internal/chronotime"
	"otto/internal/core"
	"time"
)

const (
	SessionTokenTTLDays              = 30
	APITokenTTLDays                  = 3650
	SessionTokenLifetime             = SessionTokenTTLDays * 24 * time.Hour
	APITokenLifetime                 = APITokenTTLDays * 24 * time.Hour
	ImpersonationTokenLifetime       = 30 * time.Minute
	ShareTokenTTLMinSeconds    int64 = 60
	ShareTokenTTLMaxSeconds    int64 = 86400
	ShareOTPWindowMaxSeconds   int64 = 43200
	ShareOTPAbsoluteMaxSeconds int64 = 7 * 86400
	ShareOTPTTLSeconds         int64 = 600
	ShareOTPMaxFailures        int64 = 5
)

// GenerateToken returns the raw bearer once. Persistence must use TokenHash.
func GenerateToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", core.Error{Kind: core.Internal, Detail: "generate token: " + err.Error()}
	}
	return hex.EncodeToString(b[:]), nil
}
func TokenHash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}
func TokenExpired(expiresAt, now chronotime.Time) bool { return !expiresAt.After(now) }

// ParseTokenTimestamp follows chrono's RFC3339 grammar, including its
// lowercase and space separators, rather than Go's looser fallback parser.
func ParseTokenTimestamp(s string) (chronotime.Time, error) {
	v, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return chronotime.Time{}, core.Error{Kind: core.Internal, Detail: "bad timestamp '" + s + "': " + e.Error()}
	}
	return v, nil
}
func ClampShareTokenTTL(seconds int64) int64 {
	if seconds < ShareTokenTTLMinSeconds {
		return ShareTokenTTLMinSeconds
	}
	if seconds > ShareTokenTTLMaxSeconds {
		return ShareTokenTTLMaxSeconds
	}
	return seconds
}

// TokenTouchResult describes a prospective update, without changing storage.
type TokenTouchResult struct {
	Touch                 bool
	LastSeenAt, ExpiresAt chronotime.Time
}

// TokenTouch preserves the source's strict >1h throttle and legacy-kind
// sliding behavior. Shares never touch; fixed kinds only update last-used.
func TokenTouch(kind string, lastSeen, expiresAt, now chronotime.Time) TokenTouchResult {
	out := TokenTouchResult{LastSeenAt: lastSeen, ExpiresAt: expiresAt}
	age := now.Sub(lastSeen)
	if kind == "share" || age.NumSeconds() < 3600 || age.NumSeconds() == 3600 && age.SubsecNanos() <= 0 {
		return out
	}
	out.Touch = true
	out.LastSeenAt = now
	switch kind {
	case "api", "mcp", "agent_mcp", "impersonation":
	default:
		days, e := chronotime.DeltaDays(SessionTokenTTLDays)
		if e != nil {
			panic(e)
		}
		next, e := now.CheckedAdd(days)
		if e != nil {
			panic(e)
		}
		out.ExpiresAt = next
	}
	return out
}
