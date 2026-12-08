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
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

var bg = context.Background()

func fixture(t *testing.T) (*Repo, *state.Store, string, string) {
	t.Helper()
	s, e := state.Open(bg, filepath.Join(t.TempDir(), "auth.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(bg, "owner", "fixture", "Owner", true)
	if e != nil {
		t.Fatal(e)
	}
	v, e := identity.New(s).Create(bg, "other", "fixture", "Other", false)
	if e != nil {
		t.Fatal(e)
	}
	return New(s), s, u.ID, v.ID
}
func exec(t *testing.T, s *state.Store, q string, a ...any) {
	t.Helper()
	if e := s.WithWrite(bg, func(tx *sql.Tx) error { _, e := tx.ExecContext(bg, q, a...); return e }); e != nil {
		t.Fatal(e)
	}
}
func session(t *testing.T, s *state.Store, owner string) string {
	t.Helper()
	id := core.NewID()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	exec(t, s, `INSERT OR IGNORE INTO workspaces(id,name,root_path,created_at) VALUES('ws','WS','/tmp',?)`, now)
	exec(t, s, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES(?,'ws','agent','shell','Test','running','/tmp',?,?,?)`, id, owner, now, now)
	return id
}
func ptr[T any](v T) *T { return &v }
func mustAuth(t *testing.T, r *Repo, token string) Context {
	t.Helper()
	c, e := r.Authenticate(bg, token)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func denied(t *testing.T, r *Repo, token string) {
	t.Helper()
	_, e := r.Authenticate(bg, token)
	var v core.Error
	if !errors.As(e, &v) || v.Kind != core.Unauthorized {
		t.Fatalf("want unauthorized got %v", e)
	}
}
func TestSessionAndAPILifecycle(t *testing.T) {
	r, s, u, v := fixture(t)
	c := NewCache(true)
	defer c.Close()
	cached := WithCache(s, c)
	tok, e := r.Issue(bg, u)
	if e != nil {
		t.Fatal(e)
	}
	a := mustAuth(t, cached, tok)
	if a.RealUser.ID != u || a.EffectiveUser.ID != u || a.IsScoped() {
		t.Fatal(a)
	}
	if c.Get(rbac.TokenHash(tok)) == nil {
		t.Fatal("not cached")
	}
	before := RevocationGeneration()
	if e = r.Revoke(bg, tok); e != nil {
		t.Fatal(e)
	}
	denied(t, cached, tok)
	if RevocationGeneration() == before {
		t.Fatal("no signal")
	}
	raw, info, e := r.IssueAPIToken(bg, u, ptr("ci"))
	if e != nil {
		t.Fatal(e)
	}
	if info.TokenPrefix != raw[:12] || info.SessionID != nil {
		t.Fatal(info)
	}
	list, e := r.ListAPITokens(bg, u)
	if e != nil || len(list) != 1 || list[0].ID != info.ID {
		t.Fatal(list, e)
	}
	count, e := r.CountActiveAPITokens(bg)
	if e != nil || count != 1 {
		t.Fatal(count, e)
	}
	mustAuth(t, cached, raw)
	ok, e := r.RevokeAPIToken(bg, v, info.ID)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	mustAuth(t, cached, raw)
	ok, e = r.RevokeAPIToken(bg, u, info.ID)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	denied(t, cached, raw)
	ok, e = r.RevokeAPIToken(bg, u, info.ID)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
}
func TestManagedInventoryLivenessAndRevocation(t *testing.T) {
	r, s, u, v := fixture(t)
	c := NewCache(true)
	defer c.Close()
	r = WithCache(s, c)
	sid := session(t, s, u)
	a, ai, e := r.IssueSessionAPIToken(bg, u, sid)
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := r.IssueSessionAPITokenLabeled(bg, u, sid, "custom")
	if e != nil {
		t.Fatal(e)
	}
	legacy, li, e := r.IssueAPIToken(bg, u, ptr("otto-mcp:"+sid))
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = r.IssueSessionAPIToken(bg, v, sid); e == nil {
		t.Fatal("foreign origin")
	}
	for i := 0; i < 2; i++ {
		if c := mustAuth(t, r, a); c.ManagedSessionID == nil || *c.ManagedSessionID != sid {
			t.Fatal(c)
		}
		if c := mustAuth(t, r, legacy); c.ManagedSessionID != nil {
			t.Fatal(c)
		}
	}
	list, e := r.ListAPITokens(bg, u)
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range list {
		if x.ID == ai.ID && (x.SessionID == nil || !*x.SessionExists) {
			t.Fatal(x)
		}
		if x.ID == li.ID && (x.LegacySessionID == nil || *x.LegacySessionID != sid) {
			t.Fatal(x)
		}
	}
	n, e := New(s).RevokeSessionTokens(bg, v, sid)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
	n, e = New(s).RevokeSessionTokens(bg, u, sid)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	denied(t, r, a)
	denied(t, r, b)
	mustAuth(t, r, legacy)
	fresh, _, e := r.IssueSessionAPIToken(bg, u, sid)
	if e != nil {
		t.Fatal(e)
	}
	mustAuth(t, r, fresh)
	exec(t, s, "DELETE FROM sessions WHERE id=?", sid)
	denied(t, r, fresh)
	mustAuth(t, r, legacy)
	list, e = r.ListAPITokens(bg, u)
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range list {
		if x.SessionExists != nil && *x.SessionExists {
			t.Fatal(x)
		}
	}
}
func TestManagedBootSweepAndKeep(t *testing.T) {
	r, s, u, _ := fixture(t)
	sid := session(t, s, u)
	keep := session(t, s, u)
	dead, info, e := r.IssueSessionAPIToken(bg, u, sid)
	if e != nil {
		t.Fatal(e)
	}
	live, _, e := r.IssueSessionAPIToken(bg, u, keep)
	if e != nil {
		t.Fatal(e)
	}
	pat, _, e := r.IssueAPIToken(bg, u, nil)
	if e != nil {
		t.Fatal(e)
	}
	n, e := r.ExpireManagedSessionTokensExcept(bg, []string{keep})
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	denied(t, r, dead)
	mustAuth(t, r, live)
	mustAuth(t, r, pat)
	var rows int
	if e = s.Reader.QueryRow("SELECT COUNT(*) FROM auth_sessions WHERE id=?", info.ID).Scan(&rows); e != nil || rows != 1 {
		t.Fatal(rows, e)
	}
	n, e = r.ExpireManagedSessionTokens(bg)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	n, e = r.ExpireManagedSessionTokens(bg)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestLegacyLabelSweep(t *testing.T) {
	r, s, u, v := fixture(t)
	own := session(t, s, u)
	foreign := session(t, s, v)
	gone := core.NewID()
	cut := addTime(chronotime.Now(), -time.Hour)
	var revoked, kept []string
	for _, tc := range []struct {
		label     string
		old, kill bool
	}{{"otto-mcp:" + own, true, true}, {"otto-mcp:" + gone, true, true}, {"otto-mcp:" + foreign, true, false}, {"otto-mcp:my-laptop", true, false}, {"otto-mcp:" + gone, false, false}} {
		raw, info, e := r.IssueAPIToken(bg, u, &tc.label)
		if e != nil {
			t.Fatal(e)
		}
		if tc.old {
			exec(t, s, "UPDATE auth_sessions SET created_at=? WHERE id=?", stamp(addTime(cut, -time.Hour)), info.ID)
		}
		if tc.kill {
			revoked = append(revoked, raw)
		} else {
			kept = append(kept, raw)
		}
	}
	n, e := r.ExpireLegacySessionLabelTokens(bg, cut)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	for _, raw := range revoked {
		denied(t, r, raw)
	}
	for _, raw := range kept {
		mustAuth(t, r, raw)
	}
	n, e = r.ExpireLegacySessionLabelTokens(bg, cut)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestMCPScopesRotationAndLegacyIsolation(t *testing.T) {
	r, s, u, v := fixture(t)
	c := NewCache(true)
	defer c.Close()
	r = WithCache(s, c)
	scope := MCPScope{Tools: ptr([]string{"list_workflows"}), WorkspaceID: ptr("ws")}
	old, info, e := r.IssueMCPTokenWithScope(bg, u, ptr("scoped"), scope)
	if e != nil {
		t.Fatal(e)
	}
	other, _, e := r.IssueMCPTokenWithScope(bg, v, nil, UnrestrictedMCPScope())
	if e != nil {
		t.Fatal(e)
	}
	legacy, e := r.IssueMCPToken(bg, u, ptr(LegacyOttoMCPServerLabel))
	if e != nil {
		t.Fatal(e)
	}
	ctx := mustAuth(t, r, old)
	if !ctx.MCPOnly || ctx.MCPInternal || !reflect.DeepEqual(*ctx.MCPScope, scope) {
		t.Fatal(ctx)
	}
	owner, e := r.MCPTokenOwner(bg, info.ID)
	if e != nil || owner == nil || *owner != u {
		t.Fatal(owner, e)
	}
	prefix, e := r.MCPTokenPrefix(bg, u)
	if e != nil || prefix == nil || *prefix != legacy[:12] {
		t.Fatal(prefix, e)
	}
	rot, e := r.RotateMCPToken(bg, info.ID)
	if e != nil || rot == nil || rot.Info.ID == info.ID || rot.Token == old || !reflect.DeepEqual(rot.Info.Scope, scope) {
		t.Fatal(rot, e)
	}
	denied(t, r, old)
	mustAuth(t, r, rot.Token)
	mustAuth(t, r, other)
	rot2, e := r.RotateMCPToken(bg, info.ID)
	if e != nil || rot2 != nil {
		t.Fatal(rot2, e)
	}
	n, e := r.RevokeMCPTokens(bg, u)
	if e != nil || n != 1 {
		t.Fatal(n, e)
	}
	denied(t, r, legacy)
	mustAuth(t, r, rot.Token)
	list, e := r.ListMCPTokens(bg)
	if e != nil || len(list) != 2 {
		t.Fatal(list, e)
	}
	ok, e := r.RevokeMCPTokenByID(bg, rot.Info.ID)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	denied(t, r, rot.Token)
	owner, e = r.MCPTokenOwner(bg, "missing")
	if e != nil || owner != nil {
		t.Fatal(owner, e)
	}
}
func TestMCPRotationAtomicFailureAndConcurrency(t *testing.T) {
	r, s, u, _ := fixture(t)
	raw, info, e := r.IssueMCPTokenWithScope(bg, u, nil, UnrestrictedMCPScope())
	if e != nil {
		t.Fatal(e)
	}
	exec(t, s, `CREATE TRIGGER fail_mcp_insert BEFORE INSERT ON auth_sessions BEGIN SELECT RAISE(ABORT,'disk full'); END`)
	if _, e = r.RotateMCPToken(bg, info.ID); e == nil {
		t.Fatal("insert should fail")
	}
	mustAuth(t, r, raw)
	exec(t, s, "DROP TRIGGER fail_mcp_insert")
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x, e := r.RotateMCPToken(bg, info.ID)
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				t.Error(e)
			}
			if x != nil {
				wins++
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatal(wins)
	}
}
func TestVaultReviewerScopeAndFailClosed(t *testing.T) {
	r, s, u, v := fixture(t)
	sid := session(t, s, u)
	raw, id, e := r.IssueVaultReviewerToken(bg, u, nil, sid, "ws")
	if e != nil {
		t.Fatal(e)
	}
	a := mustAuth(t, r, raw)
	if !a.MCPOnly || !a.MCPInternal || a.MCPSessionID == nil || *a.MCPSessionID != sid || a.ManagedSessionID == nil || a.MCPScope.AllowWrites || len(*a.MCPScope.Tools) != 8 {
		t.Fatal(a)
	}
	if a.MCPScope.DenyReason("vault_read", false, ptr("ws")) != nil || a.MCPScope.DenyReason("vault_write", true, nil) == nil {
		t.Fatal(a)
	}
	exec(t, s, "UPDATE auth_sessions SET mcp_scope=NULL WHERE id=?", id)
	denied(t, r, raw)
	ok, e := r.RevokeVaultReviewerToken(bg, v, id)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	ok, e = r.RevokeVaultReviewerToken(bg, u, id)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
}
func TestLegacyMCPMalformedScopeFallback(t *testing.T) {
	r, s, u, _ := fixture(t)
	raw, info, e := r.IssueMCPTokenWithScope(bg, u, nil, MCPScope{})
	if e != nil {
		t.Fatal(e)
	}
	for _, value := range []any{nil, "garbage"} {
		exec(t, s, "UPDATE auth_sessions SET mcp_scope=? WHERE id=?", value, info.ID)
		c := mustAuth(t, r, raw)
		if !c.MCPScope.AllowWrites || c.MCPScope.Tools != nil {
			t.Fatal(c)
		}
	}
}
func TestImpersonationNeverCachedDisabledAndExpiry(t *testing.T) {
	r, s, u, v := fixture(t)
	cache := NewCache(true)
	defer cache.Close()
	r = WithCache(s, cache)
	raw, e := r.IssueImpersonationToken(bg, u, v, 30*time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	c := mustAuth(t, r, raw)
	if c.RealUser.ID != u || c.EffectiveUser.ID != v || c.Scope != nil || cache.Get(rbac.TokenHash(raw)) != nil {
		t.Fatal(c)
	}
	exec(t, s, "UPDATE users SET disabled=1 WHERE id=?", v)
	denied(t, r, raw)
	exec(t, s, "UPDATE users SET disabled=0 WHERE id=?", v)
	exec(t, s, "UPDATE auth_sessions SET expires_at=? WHERE token_hash=?", time.Now().Add(-time.Second).Format(time.RFC3339Nano), rbac.TokenHash(raw))
	denied(t, r, raw)
}
func TestShareRolesTTLListsOwnerAndNoRoot(t *testing.T) {
	r, s, u, v := fixture(t)
	cache := NewCache(true)
	defer cache.Close()
	r = WithCache(s, cache)
	for _, role := range []Role{Viewer, Editor} {
		raw, info, e := r.IssueShareToken(bg, u, "S1", role, 999999, nil)
		if e != nil {
			t.Fatal(e)
		}
		c := mustAuth(t, r, raw)
		if c.RealUser.IsRoot || c.EffectiveUser.IsRoot || c.RealUser.ID != u || c.Scope == nil || c.Scope.Role != role || c.Scope.OTPPending || cache.Get(rbac.TokenHash(raw)) != nil || !sameDuration(info.ExpiresAt.Sub(info.CreatedAt), 24*time.Hour) {
			t.Fatal(c, info)
		}
		exec(t, s, "UPDATE auth_sessions SET last_seen_at=? WHERE id=?", time.Now().Add(-2*time.Hour).Format(time.RFC3339Nano), info.ID)
		mustAuth(t, r, raw)
		var expiry string
		s.Reader.QueryRow("SELECT expires_at FROM auth_sessions WHERE id=?", info.ID).Scan(&expiry)
		parsed, _ := rbac.ParseTokenTimestamp(expiry)
		if !parsed.Equal(info.ExpiresAt) {
			t.Fatal("slid share")
		}
		if e = r.RevokeShare(bg, v, info.ID); e != nil {
			t.Fatal(e)
		}
		mustAuth(t, r, raw)
		sid, e := r.ShareSessionID(bg, u, info.ID)
		if e != nil || sid == nil || *sid != "S1" {
			t.Fatal(sid, e)
		}
	}
	if _, _, e := r.IssueShareToken(bg, u, "S1", Admin, 60, nil); e == nil {
		t.Fatal("admin share")
	}
	_, floor, e := r.IssueShareToken(bg, u, "S2", Viewer, -1, nil)
	if e != nil || !sameDuration(floor.ExpiresAt.Sub(floor.CreatedAt), time.Minute) {
		t.Fatal(floor, e)
	}
	list, e := r.ListSharesForSession(bg, "S1")
	if e != nil || len(list) != 2 {
		t.Fatal(list, e)
	}
	all, e := r.ListSharesForUser(bg, u)
	if e != nil || len(all) != 3 {
		t.Fatal(all, e)
	}
	ids, e := r.RevokeAllSharesForUser(bg, u)
	if e != nil || len(ids) != 2 {
		t.Fatal(ids, e)
	}
	all, e = r.ListSharesForUser(bg, u)
	if e != nil || len(all) != 0 {
		t.Fatal(all, e)
	}
}
func TestShareOTPHashSingleUseBurnExtendAndWindow(t *testing.T) {
	r, s, u, _ := fixture(t)
	raw, otp, info, e := r.IssueShareOTPToken(bg, u, "S1", Editor, 999999, nil, "guest@example.com")
	if e != nil {
		t.Fatal(e)
	}
	if len(otp) != 6 || !sameDuration(info.ExpiresAt.Sub(info.CreatedAt), 12*time.Hour) {
		t.Fatal(otp, info)
	}
	var hash string
	s.Reader.QueryRow("SELECT otp_hash FROM auth_sessions WHERE id=?", info.ID).Scan(&hash)
	if !strings.HasPrefix(hash, "$argon2id$") || hash == otp || hash == rbac.TokenHash(otp) {
		t.Fatal("weak OTP storage")
	}
	if !mustAuth(t, r, raw).Scope.OTPPending {
		t.Fatal("not pending")
	}
	wrong := "000000"
	if wrong == otp {
		wrong = "111111"
	}
	for i := 1; i <= 5; i++ {
		got, e := r.VerifyShareOTPOutcome(bg, raw, wrong)
		want := OTPRejected
		if i == 5 {
			want = OTPBurned
		}
		if e != nil || got != want {
			t.Fatal(i, got, e)
		}
	}
	ok, e := r.VerifyShareOTP(bg, raw, otp)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	id, e := r.ExtendableShareID(bg, raw)
	if e != nil || id == nil || *id != info.ID {
		t.Fatal(id, e)
	}
	fresh, e := r.ExtendShareOTP(bg, raw)
	if e != nil || fresh == nil || fresh.RecipientEmail != "guest@example.com" || fresh.OwnerID != u {
		t.Fatal(fresh, e)
	}
	ok, e = r.VerifyShareOTP(bg, raw, fresh.OTP)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	ok, e = r.VerifyShareOTP(bg, raw, fresh.OTP)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	if mustAuth(t, r, raw).Scope.OTPPending {
		t.Fatal("still pending")
	}
	if _, e = r.ExtendableShareID(bg, raw); e == nil {
		t.Fatal("kick verified guest")
	}
	exec(t, s, "UPDATE auth_sessions SET max_expires_at=? WHERE id=?", time.Now().Add(-time.Minute).Unix(), info.ID)
	if !mustAuth(t, r, raw).Scope.OTPPending {
		t.Fatal("not repending")
	}
	fresh, e = r.ExtendShareOTP(bg, raw)
	if e != nil || fresh == nil {
		t.Fatal(fresh, e)
	}
	exec(t, s, "UPDATE auth_sessions SET otp_expires_at=? WHERE id=?", time.Now().Add(-time.Minute).Unix(), info.ID)
	ok, e = r.VerifyShareOTP(bg, raw, fresh.OTP)
	if e != nil || ok {
		t.Fatal(ok, e)
	}
}
func TestOTPDormantAbsoluteLifetimeAndLists(t *testing.T) {
	r, s, u, _ := fixture(t)
	raw, _, info, e := r.IssueShareOTPToken(bg, u, "S1", Viewer, 60, nil, "guest@example.com")
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	exec(t, s, "UPDATE auth_sessions SET created_at=?,expires_at=? WHERE id=?", now.Add(-7*24*time.Hour+time.Hour).Format(time.RFC3339Nano), now.Add(-time.Minute).Format(time.RFC3339Nano), info.ID)
	list, e := r.ListSharesForSession(bg, "S1")
	if e != nil || len(list) != 1 || !list[0].Dormant {
		t.Fatal(list, e)
	}
	fresh, e := r.ExtendShareOTP(bg, raw)
	if e != nil || fresh == nil {
		t.Fatal(fresh, e)
	}
	var expiry string
	s.Reader.QueryRow("SELECT expires_at FROM auth_sessions WHERE id=?", info.ID).Scan(&expiry)
	got, _ := rbac.ParseTokenTimestamp(expiry)
	if got.After(authChrono(t, now.Add(time.Hour))) {
		t.Fatal("absolute cap")
	}
	exec(t, s, "UPDATE auth_sessions SET created_at=? WHERE id=?", now.Add(-8*24*time.Hour).Format(time.RFC3339Nano), info.ID)
	if _, e = r.ExtendShareOTP(bg, raw); e == nil {
		t.Fatal("expired absolute lifetime")
	}
	if e = r.RevokeShare(bg, u, info.ID); e != nil {
		t.Fatal(e)
	}
	denied(t, r, raw)
}
func TestPurgeAndRevokeAllKinds(t *testing.T) {
	r, s, u, _ := fixture(t)
	cache := NewCache(true)
	defer cache.Close()
	r = WithCache(s, cache)
	var raws []string
	for _, kind := range []string{"session", "api", "agent_mcp", "impersonation", "share", "mcp"} {
		raw, e := r.Issue(bg, u)
		if e != nil {
			t.Fatal(e)
		}
		exec(t, s, "UPDATE auth_sessions SET kind=?,expires_at=? WHERE token_hash=?", kind, time.Now().Add(-30*24*time.Hour).Format(time.RFC3339Nano), rbac.TokenHash(raw))
		raws = append(raws, raw)
	}
	n, e := r.PurgeExpired(bg, 7)
	if e != nil || n != 4 {
		t.Fatal(n, e)
	}
	n, e = r.RevokeAllForUser(bg, u)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	for _, raw := range raws {
		denied(t, r, raw)
	}
	tok, e := r.Issue(bg, u)
	if e != nil {
		t.Fatal(e)
	}
	mustAuth(t, r, tok)
	if _, e = New(s).RevokeAllForUser(bg, u); e != nil {
		t.Fatal(e)
	}
	denied(t, r, tok)
}

func TestSourceShareExpiredPlainOTPAndRevokeAll(t *testing.T) {
	r, s, u, v := fixture(t)
	raw, info, e := r.IssueShareToken(bg, u, "S1", Viewer, 3600, ptr("a"))
	if e != nil {
		t.Fatal(e)
	}
	ok, e := r.VerifyShareOTP(bg, raw, "000000")
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	if id, e := r.ExtendableShareID(bg, raw); e != nil || id != nil {
		t.Fatal(id, e)
	}
	if x, e := r.ExtendShareOTP(bg, raw); e != nil || x != nil {
		t.Fatal(x, e)
	}
	exec(t, s, "UPDATE auth_sessions SET expires_at=? WHERE id=?", stamp(authChrono(t, time.Now().Add(-time.Hour))), info.ID)
	denied(t, r, raw)
	list, e := r.ListSharesForSession(bg, "S1")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	live, liveInfo, e := r.IssueShareToken(bg, u, "S1", Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = r.RevokeShare(bg, u, liveInfo.ID); e != nil {
		t.Fatal(e)
	}
	denied(t, r, live)
	list, e = r.ListSharesForSession(bg, "S1")
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
	login, e := r.Issue(bg, u)
	if e != nil {
		t.Fatal(e)
	}
	pat, _, e := r.IssueAPIToken(bg, u, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := r.IssueShareToken(bg, u, "S2", Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	other, e := r.Issue(bg, v)
	if e != nil {
		t.Fatal(e)
	}
	for _, token := range []string{login, pat, share} {
		mustAuth(t, r, token)
	}
	n, e := r.RevokeAllForUser(bg, u)
	if e != nil || n != 5 {
		t.Fatal(n, e)
	}
	for _, token := range []string{login, pat, share} {
		denied(t, r, token)
	}
	mustAuth(t, r, other)
}
func TestSourceCachedRevokeAllAndImpersonationRevocation(t *testing.T) {
	r, s, u, v := fixture(t)
	cache := NewCache(true)
	defer cache.Close()
	cached := WithCache(s, cache)
	a, e := r.Issue(bg, u)
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := r.IssueAPIToken(bg, u, nil)
	if e != nil {
		t.Fatal(e)
	}
	other, e := r.Issue(bg, v)
	if e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{a, b, other} {
		mustAuth(t, cached, raw)
	}
	if _, e = r.RevokeAllForUser(bg, u); e != nil {
		t.Fatal(e)
	}
	denied(t, cached, a)
	denied(t, cached, b)
	mustAuth(t, cached, other)
	imp, e := r.IssueImpersonationToken(bg, v, v, time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	mustAuth(t, cached, imp)
	if cache.Get(rbac.TokenHash(imp)) != nil {
		t.Fatal("cached impersonation")
	}
	if e = r.Revoke(bg, imp); e != nil {
		t.Fatal(e)
	}
	denied(t, cached, imp)
	expired, e := r.IssueImpersonationToken(bg, v, v, -time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	denied(t, cached, expired)
}
func TestSourceOTPGeneratorAndWindowReset(t *testing.T) {
	for i := 0; i < 200; i++ {
		otp, e := GenerateOTP()
		if e != nil || len(otp) != 6 || strings.Trim(otp, "0123456789") != "" {
			t.Fatal(otp, e)
		}
	}
	r, s, u, _ := fixture(t)
	raw, otp, info, e := r.IssueShareOTPToken(bg, u, "S1", Viewer, 3600, nil, "g@example.com")
	if e != nil {
		t.Fatal(e)
	}
	wrong := "000000"
	if wrong == otp {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		if _, e = r.VerifyShareOTPOutcome(bg, raw, wrong); e != nil {
			t.Fatal(e)
		}
	}
	fresh, e := r.ExtendShareOTP(bg, raw)
	if e != nil || fresh == nil {
		t.Fatal(fresh, e)
	}
	wrong = "000000"
	if wrong == fresh.OTP {
		wrong = "111111"
	}
	for i := 0; i < 4; i++ {
		ok, e := r.VerifyShareOTP(bg, raw, wrong)
		if e != nil || ok {
			t.Fatal(ok, e)
		}
	}
	ok, e := r.VerifyShareOTP(bg, raw, fresh.OTP)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	if _, e = r.ExtendShareOTP(bg, raw); e == nil {
		t.Fatal("verified share extend")
	}
	exec(t, s, "UPDATE auth_sessions SET created_at=?,expires_at=?,max_expires_at=? WHERE id=?", stamp(authChrono(t, time.Now().Add(-8*24*time.Hour))), stamp(authChrono(t, time.Now().Add(-time.Hour))), time.Now().Add(-time.Hour).Unix(), info.ID)
	list, e := r.ListSharesForUser(bg, u)
	if e != nil || len(list) != 0 {
		t.Fatal(list, e)
	}
}

func authChrono(t *testing.T, v time.Time) chronotime.Time {
	t.Helper()
	out, e := chronotime.FromTime(v)
	if e != nil {
		t.Fatal(e)
	}
	return out
}
func sameDuration(d chronotime.Delta, want time.Duration) bool {
	out, e := d.ToDuration()
	return e == nil && out == want
}
