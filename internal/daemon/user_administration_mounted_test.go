package daemon

import (
	"context"
	"encoding/json"
	"math"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/rbac"
	"strings"
	"testing"
	"time"
)

func TestIntegratedGlobalUserAdminMissingRoutes(t *testing.T) {
	t.Parallel()
	f, _, _ := workbenchActualFixture(t)
	for _, tc := range []struct{ method, path string }{{"GET", "/api/v1/users/missing/grants"}, {"PUT", "/api/v1/users/missing/grants"}, {"POST", "/api/v1/admin/impersonate/missing"}, {"POST", "/api/v1/admin/impersonate/stop"}} {
		status(t, call(t, f.app.handler, tc.method, tc.path, "", "", nil), 401)
	}
}

func TestIntegratedGlobalUserAdminGrantsAndSourceExtraction(t *testing.T) {
	t.Parallel()
	f, root, _ := workbenchActualFixture(t)
	ctx := context.Background()
	target, _ := seedAccount(t, f, "global-target", false)
	p := "/api/v1/users/" + target.ID + "/grants"
	if cap, e := f.app.grants.CapabilityOf(ctx, target, access.Git); e != nil || cap != access.None {
		t.Fatal(cap, e)
	}
	body := `{"grants":[{"feature":"database","capability":"view"},{"feature":"git","capability":"edit"}]}`
	status(t, call(t, f.app.handler, "PUT", p, body, root, nil), 200)
	got := call(t, f.app.handler, "GET", p, "", root, nil)
	status(t, got, 200)
	if got.Body.String() != body {
		t.Fatal(got.Body.String())
	}
	head := call(t, f.app.handler, "HEAD", p, "", root, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != got.Header().Get("Content-Length") {
		t.Fatal(head.Body.String(), head.Header())
	}
	if cap, e := f.app.grants.CapabilityOf(ctx, target, access.Git); e != nil || cap != access.Edit {
		t.Fatal("warm grant cache was not invalidated", cap, e)
	}
	admin, at := seedAccount(t, f, "global-admin", false)
	if e := f.app.grants.SetGrants(ctx, admin.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/users", "", at, nil), 200)
	for _, method := range []string{"GET", "PUT"} {
		r := call(t, f.app.handler, method, p, body, at, nil)
		status(t, r, 403)
		if !strings.Contains(r.Body.String(), "requires root") {
			t.Fatal(r.Body.String())
		}
	}
	// JSON extraction precedes the root-only handler, feature policy precedes it.
	status(t, call(t, f.app.handler, "PUT", p, `{`, at, nil), 400)
	_, plain := seedAccount(t, f, "global-plain", false)
	status(t, call(t, f.app.handler, "PUT", p, `{`, plain, nil), 403)
	status(t, call(t, f.app.handler, "PUT", p, "", root, nil), 415)
	for _, v := range []struct {
		body    string
		want    int
		message string
	}{
		{`{"grants":[{"feature":"unknown","capability":"view"}]}`, 400, "unknown feature 'unknown'"},
		{`{"grants":[{"feature":"git","capability":"bogus"}]}`, 400, "unknown capability 'bogus'"},
		{`{"grants":[{"feature":"<source>&","capability":"view"}]}`, 400, "<source>&"},
		{`{"grants":[{"feature":7,"capability":"view"}]}`, 422, ""},
		{`{"grants":null}`, 422, ""},
	} {
		r := call(t, f.app.handler, "PUT", p, v.body, root, nil)
		status(t, r, v.want)
		if !strings.Contains(r.Body.String(), v.message) {
			t.Fatal(r.Body.String())
		}
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/users/missing/grants", `{"grants":[{"feature":"unknown","capability":"view"}]}`, root, nil), 404)
	// Serde structs also accept positional arrays; Go case aliases must not win.
	r := call(t, f.app.handler, "PUT", p, `[[["git","view"]]]`, root, nil)
	status(t, r, 200)
	if r.Body.String() != `{"grants":[{"feature":"git","capability":"view"}]}` {
		t.Fatal(r.Body.String())
	}
	status(t, call(t, f.app.handler, "PUT", p, `{"grants":[{"feature":"git","Feature":"database","capability":"edit","Capability":"admin"}]}`, root, nil), 200)
	pairs, e := f.app.grants.GrantsFor(ctx, target.ID)
	if e != nil || len(pairs) != 1 || pairs[0].Feature != access.Git || pairs[0].Capability != access.Edit {
		t.Fatal(pairs, e)
	}
	status(t, call(t, f.app.handler, "PUT", p, `{"grants":[{"feature":"git","capability":"view"},{"feature":"git","capability":"edit"}]}`, root, nil), 500)
	pairs, e = f.app.grants.GrantsFor(ctx, target.ID)
	if e != nil || len(pairs) != 1 || pairs[0].Capability != access.Edit {
		t.Fatal("replace transaction did not rollback", pairs, e)
	}
	status(t, call(t, f.app.handler, "PUT", p, `{"grants":[{"feature":"git","capability":"none"}]}`, root, nil), 200)
	r = call(t, f.app.handler, "GET", p, "", root, nil)
	status(t, r, 200)
	if r.Body.String() != `{"grants":[]}` {
		t.Fatal(r.Body.String())
	}
}

func TestIntegratedGlobalUserAdminSourceAuditBestEffort(t *testing.T) {
	t.Parallel()
	f, root, _ := workbenchActualFixture(t)
	ctx := context.Background()
	target, _ := seedAccount(t, f, "grant-audit-target", false)
	p := "/api/v1/users/" + target.ID + "/grants"
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	r := call(t, f.app.handler, "PUT", p, `{"grants":[{"feature":"git","capability":"edit"}]}`, root, nil)
	status(t, r, 200)
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	event, e := sub.Recv(wait)
	if e != nil {
		t.Fatal(e)
	}
	if change, ok := event.(events.ResourceAccessChanged); !ok || change.Kind != nil || change.ResourceID != nil {
		t.Fatal("missing source global access-change notification", event)
	}
	var actor, gotTarget, detail string
	if e := f.store.Reader.QueryRowContext(ctx, "SELECT user_id,target,detail FROM audit_log WHERE action='grant.changed'").Scan(&actor, &gotTarget, &detail); e != nil {
		t.Fatal(e)
	}
	a, e := auth.New(f.store).Authenticate(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	if actor != a.EffectiveUser.ID || gotTarget != target.ID || detail != `{"new":[{"feature":"git","capability":"edit"}],"old":[]}` {
		t.Fatal(actor, gotTarget, detail)
	}
	if _, e = f.store.Writer.ExecContext(ctx, "CREATE TRIGGER private_fail_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(FAIL,'private audit failure'); END"); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "PUT", p, `{"grants":[]}`, root, nil), 200)
	if rows, e := f.app.grants.GrantsFor(ctx, target.ID); e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}

func TestIntegratedGlobalUserAdminImpersonationSourceFlows(t *testing.T) {
	t.Parallel()
	f, root, _ := workbenchActualFixture(t)
	ctx := context.Background()
	tokens := auth.New(f.store)
	admin, at := seedAccount(t, f, "imp-admin", false)
	target, _ := seedAccount(t, f, "imp-target", false)
	if e := f.app.grants.SetGrants(ctx, admin.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	if e := f.app.grants.SetGrants(ctx, target.ID, []access.Grant{{Feature: access.Database, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	start := "/api/v1/admin/impersonate/" + target.ID
	r := call(t, f.app.handler, "POST", start, "", at, nil)
	status(t, r, 200)
	token := jsonBody(t, r)["token"].(string)
	a, e := tokens.Authenticate(ctx, token)
	if e != nil || a.RealUser.ID != admin.ID || a.EffectiveUser.ID != target.ID {
		t.Fatal(a, e)
	}
	if cap, e := f.app.grants.CapabilityOf(ctx, a.EffectiveUser, access.Database); e != nil || cap != access.Edit {
		t.Fatal(cap, e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/users", "", token, nil), 403)
	status(t, call(t, f.app.handler, "POST", "/api/v1/auth/tokens", `{}`, token, nil), 403)
	var ttl float64
	var expires string
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT (julianday(expires_at)-julianday(created_at))*86400,expires_at FROM auth_sessions WHERE token_hash=?", rbac.TokenHash(token)).Scan(&ttl, &expires); e != nil || math.Abs(ttl-1800) > .1 {
		t.Fatal(ttl, e)
	}
	if _, e = tokens.Authenticate(ctx, token); e != nil {
		t.Fatal(e)
	}
	var after string
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT expires_at FROM auth_sessions WHERE token_hash=?", rbac.TokenHash(token)).Scan(&after); e != nil || after != expires {
		t.Fatal(after, expires, e)
	}
	var actor, gotTarget, raw string
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT user_id,target,detail FROM audit_log WHERE action='impersonate.start'").Scan(&actor, &gotTarget, &raw); e != nil {
		t.Fatal(e)
	}
	var d map[string]string
	if e = json.Unmarshal([]byte(raw), &d); e != nil || actor != admin.ID || gotTarget != target.ID || d["real_user_id"] != admin.ID || d["effective_user_id"] != target.ID || d["effective_username"] != target.Username {
		t.Fatal(actor, gotTarget, d, e)
	}
	// A real DB route must authorize the effective user's View grant, not the
	// real admin's identity, before any missing connection/SQL execution.
	if e := f.app.grants.SetGrants(ctx, target.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/connections/source-missing/db/query", `{}`, token, nil), 403)
	// Changing the effective user's grant permits reaching the no-nesting handler;
	// it must still reject laundering the real owner's credential into another.
	if e = f.app.grants.SetGrants(ctx, target.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	nested := call(t, f.app.handler, "POST", "/api/v1/admin/impersonate/missing", "", token, nil)
	status(t, nested, 403)
	if !strings.Contains(nested.Body.String(), "cannot impersonate while impersonating") {
		t.Fatal(nested.Body.String())
	}
	// Stop remains self-scoped even after all target feature grants disappear.
	if e = f.app.grants.SetGrants(ctx, target.ID, nil); e != nil {
		t.Fatal(e)
	}
	stop := call(t, f.app.handler, "POST", "/api/v1/admin/impersonate/stop", "", token, nil)
	status(t, stop, 204)
	if stop.Body.Len() != 0 {
		t.Fatal(stop.Body.String())
	}
	if _, e = tokens.Authenticate(ctx, token); e == nil {
		t.Fatal("stop did not revoke")
	}
	if _, e = tokens.Authenticate(ctx, at); e != nil {
		t.Fatal("stop revoked original admin token", e)
	}
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT user_id,target,detail FROM audit_log WHERE action='impersonate.stop'").Scan(&actor, &gotTarget, &raw); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal([]byte(raw), &d); e != nil || actor != admin.ID || gotTarget != target.ID || d["real_user_id"] != admin.ID || d["effective_user_id"] != target.ID {
		t.Fatal(actor, gotTarget, d, e)
	}
	// Source stop also revokes an ordinary presented session, rather than root-gating.
	_, plain := seedAccount(t, f, "stop-plain", false)
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/impersonate/stop", "", plain, nil), 204)
	if _, e = tokens.Authenticate(ctx, plain); e == nil {
		t.Fatal("ordinary stop must revoke presented token")
	}
	_ = root
}

func TestIntegratedGlobalUserAdminImpersonationGuards(t *testing.T) {
	t.Parallel()
	f, root, _ := workbenchActualFixture(t)
	ctx := context.Background()
	admin, at := seedAccount(t, f, "guard-admin", false)
	target, _ := seedAccount(t, f, "guard-target", false)
	if e := f.app.grants.SetGrants(ctx, admin.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	rootActor, e := auth.New(f.store).Authenticate(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	disabled := true
	off, _ := seedAccount(t, f, "guard-disabled", false)
	if _, e := identity.New(f.store).Update(ctx, off.ID, nil, nil, &disabled); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		id, token string
		want      int
		message   string
	}{{rootActor.RealUser.ID, at, 403, "cannot impersonate the root user"}, {admin.ID, at, 403, "cannot impersonate yourself"}, {off.ID, at, 403, "target user is disabled"}, {"missing", at, 404, ""}, {target.ID, "", 401, ""}} {
		r := call(t, f.app.handler, "POST", "/api/v1/admin/impersonate/"+tc.id, "", tc.token, nil)
		status(t, r, tc.want)
		if !strings.Contains(r.Body.String(), tc.message) {
			t.Fatal(r.Body.String())
		}
	}
	other, _ := seedAccount(t, f, "guard-other-admin", false)
	if e := f.app.grants.SetGrants(ctx, other.ID, []access.Grant{{Feature: access.Users, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	r := call(t, f.app.handler, "POST", "/api/v1/admin/impersonate/"+other.ID, "", at, nil)
	status(t, r, 403)
	if !strings.Contains(r.Body.String(), "cannot impersonate a Users-admin") {
		t.Fatal(r.Body.String())
	}
}

func TestIntegratedGlobalUserAdminCredentialAndMethodOrdering(t *testing.T) {
	t.Parallel()
	f, root, _ := workbenchActualFixture(t)
	ctx := context.Background()
	a, e := auth.New(f.store).Authenticate(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/users/private/grants", "/api/v1/admin/impersonate/private", "/api/v1/admin/impersonate/stop"} {
		status(t, call(t, f.app.handler, "BREW", path, "", "", nil), 401)
		r := call(t, f.app.handler, "BREW", path, "", root, nil)
		status(t, r, 405)
		if r.Header().Get("Allow") == "" {
			t.Fatal(r.Header())
		}
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/users/%ff/grants", "", root, nil), 400)
	badHead := call(t, f.app.handler, "HEAD", "/api/v1/users/%ff/grants", "", root, nil)
	status(t, badHead, 400)
	if badHead.Body.Len() != 0 {
		t.Fatal("HEAD path rejection leaked body")
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/admin/impersonate/%ff", "", root, nil), 400)
	for _, tc := range []struct {
		actor                 auth.Context
		method, path, message string
	}{
		{func() auth.Context { v := a; v.MCPOnly = true; return v }(), "GET", "/api/v1/users/private/grants", "mcp-restricted"},
		{func() auth.Context { v := a; s := "missing"; v.ManagedSessionID = &s; return v }(), "PUT", "/api/v1/users/private/grants", "cannot administer"},
		{func() auth.Context { v := a; v.Scope = &auth.SessionScope{OTPPending: true}; return v }(), "GET", "/api/v1/users/private/grants", "email-OTP"},
		{func() auth.Context { v := a; v.Scope = &auth.SessionScope{}; return v }(), "POST", "/api/v1/admin/impersonate/stop", "single session"},
		{func() auth.Context { v := a; s := "missing"; v.ManagedSessionID = &s; return v }(), "POST", "/api/v1/admin/impersonate/stop", "read-only"},
	} {
		b := newUsageStalledBody()
		q := httptest.NewRequest(tc.method, tc.path, nil)
		q.Body = b
		q.Host = "localhost"
		q.RemoteAddr = "127.0.0.1:1234"
		q = q.WithContext(context.WithValue(q.Context(), resolvedFeatureKey{}, tc.actor))
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, q)
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(w.Body.String())
		}
		usageBodyUntouched(t, b)
		b.Close()
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/health", "", "", nil), 200)
}

func TestIntegratedGlobalUserAdminCloseJoinsBodyAndRejectsLate(t *testing.T) {
	t.Parallel()
	f, root, _ := workbenchActualFixture(t)
	target, _ := seedAccount(t, f, "closing-target", false)
	p := "/api/v1/users/" + target.ID + "/grants"
	body := &independentHeldBody{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader(`{"grants":[{"feature":"git","capability":"admin"}]}`)}
	defer body.Close()
	q := httptest.NewRequest("PUT", p, nil)
	q.Host = "localhost"
	q.RemoteAddr = "127.0.0.1:1234"
	q.Body = body
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Authorization", "Bearer "+root)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(w, q) }()
	select {
	case <-body.started:
	case <-time.After(time.Second):
		t.Fatal("body not admitted")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		t.Fatal("shutdown did not join")
	}
	if !body.closed.Load() {
		t.Fatal("body still open after Close")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request still running after Close")
	}
	if w.Code == 200 {
		t.Fatal("accepted a grant mutation during shutdown")
	}
	if pairs, e := f.app.grants.GrantsFor(context.Background(), target.ID); e != nil || len(pairs) != 0 {
		t.Fatal("late grant mutation", pairs, e)
	}
	status(t, call(t, f.app.handler, "GET", p, "", root, nil), 503)
	if _, e := f.store.Reader.Exec("SELECT 1"); e != nil {
		t.Fatal("borrowed Store was closed", e)
	}
}
