package auth

import (
	"context"
	"reflect"
	"testing"
	"time"

	"otto/internal/rbac"
)

// Reflection makes the baseline fail on the missing read-only behavior instead
// of a missing-symbol compile, before production implementation is introduced.
func checkContinuitySession(t *testing.T, r *Repo, ctx context.Context, raw, user string) error {
	t.Helper()
	method := reflect.ValueOf(r).MethodByName("ValidateInteractiveSession")
	if !method.IsValid() {
		t.Fatal("normal auth has no read-only ordinary-session continuity validator")
	}
	result := method.Call([]reflect.Value{reflect.ValueOf(ctx), reflect.ValueOf(raw), reflect.ValueOf(user)})
	if len(result) != 1 {
		t.Fatal("ordinary-session validator must return only error")
	}
	if result[0].IsNil() {
		return nil
	}
	err, ok := result[0].Interface().(error)
	if !ok {
		t.Fatal("ordinary-session validator returned non-error")
	}
	return err
}

func TestContinuityOrdinarySessionValidationRetainsExistingIdentityWithoutTouch(t *testing.T) {
	r, s, user, _ := fixture(t)
	token, err := r.Issue(bg, user)
	if err != nil {
		t.Fatal(err)
	}
	seen := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	expiry := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	exec(t, s, "UPDATE auth_sessions SET last_seen_at=?,expires_at=? WHERE token_hash=?", seen, expiry, rbac.TokenHash(token))
	beforeRevocations := RevocationGeneration()
	if err := checkContinuitySession(t, r, bg, token, user); err != nil {
		t.Fatal("valid ordinary copied session refused", err)
	}
	var afterSeen, afterExpiry string
	if err := s.Reader.QueryRowContext(bg, "SELECT last_seen_at,expires_at FROM auth_sessions WHERE token_hash=?", rbac.TokenHash(token)).Scan(&afterSeen, &afterExpiry); err != nil {
		t.Fatal(err)
	}
	if afterSeen != seen || afterExpiry != expiry || RevocationGeneration() != beforeRevocations {
		t.Fatal("read-only continuity validation touched expiry/last-seen or revocation state")
	}
}

func TestContinuityOrdinarySessionValidationRejectsInvalidOrDelegatedState(t *testing.T) {
	for _, kind := range []string{"wrong-token", "wrong-user", "expired", "revoked", "disabled", "api", "mcp", "agent_mcp", "share", "impersonation", "session-with-acting-target", "session-with-scope", "missing-user", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			r, s, user, other := fixture(t)
			token, err := r.Issue(bg, user)
			if err != nil {
				t.Fatal(err)
			}
			expected := user
			ctx := bg
			switch kind {
			case "wrong-token":
				token = "synthetic-absent-credential"
			case "wrong-user":
				expected = other
			case "expired":
				exec(t, s, "UPDATE auth_sessions SET expires_at=? WHERE token_hash=?", time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano), rbac.TokenHash(token))
			case "revoked":
				exec(t, s, "UPDATE auth_sessions SET revoked=1 WHERE token_hash=?", rbac.TokenHash(token))
			case "disabled":
				exec(t, s, "UPDATE users SET disabled=1 WHERE id=?", user)
			case "api", "mcp", "agent_mcp", "share", "impersonation":
				exec(t, s, "UPDATE auth_sessions SET kind=? WHERE token_hash=?", kind, rbac.TokenHash(token))
			case "session-with-acting-target":
				exec(t, s, "UPDATE auth_sessions SET acting_as_user_id=? WHERE token_hash=?", other, rbac.TokenHash(token))
			case "session-with-scope":
				exec(t, s, "UPDATE auth_sessions SET session_scope='foreign-session' WHERE token_hash=?", rbac.TokenHash(token))
			case "missing-user":
				exec(t, s, "DELETE FROM users WHERE id=?", user)
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(bg)
				cancel()
			}
			if err := checkContinuitySession(t, r, ctx, token, expected); err == nil {
				t.Fatal("invalid/delegated copied session acquired ordinary sign-in continuity")
			}
		})
	}
}
