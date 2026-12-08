package websocket

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
)

type policySessionReader struct {
	session sessionmodel.Session
	err     error
	calls   int
}

func (r *policySessionReader) Get(context.Context, string) (sessionmodel.Session, error) {
	r.calls++
	return r.session, r.err
}

type policyThrottle struct {
	locked           time.Duration
	checks, failures int
	ip               netip.Addr
}

func (t *policyThrottle) CheckShareIP(ip netip.Addr) time.Duration {
	t.checks++
	t.ip = ip
	return t.locked
}
func (t *policyThrottle) RecordShareFailure(ip netip.Addr) { t.failures++; t.ip = ip }
func policyFixture(t *testing.T) (*TerminalPolicy, *fakeAuthenticator, *fakeRoles, *policySessionReader, *policyThrottle, *int) {
	t.Helper()
	u := identity.User{ID: "person"}
	a := &fakeAuthenticator{resolved: auth.Context{RealUser: u, EffectiveUser: u}}
	roles := &fakeRoles{allowed: map[auth.Role]bool{auth.Editor: true}, calls: map[auth.Role]int{}}
	sessions := &policySessionReader{session: sessionmodel.Session{ID: "s", WorkspaceID: "w", CreatedBy: "person"}}
	throttle := &policyThrottle{}
	checks := 0
	p, e := NewTerminalPolicy(TerminalPolicyConfig{Authenticator: a, Roles: roles, Sessions: sessions, Throttle: throttle, CheckResource: func(context.Context, identity.User, sessionmodel.Session) error { checks++; return nil }})
	if e != nil {
		t.Fatal(e)
	}
	return p, a, roles, sessions, throttle, &checks
}
func policyRequest(token string) *http.Request {
	r := httptest.NewRequest("GET", "http://fixture/ws/term/s", nil)
	if token != "" {
		r.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, "+token)
	}
	r.RemoteAddr = "192.0.2.1:12345"
	return r
}
func gateStatus(t *testing.T, e error, want int) {
	t.Helper()
	var failure *TerminalGateError
	if !errors.As(e, &failure) || failure.Status != want {
		t.Fatalf("got %v want status%d", e, want)
	}
}
func TestTerminalPolicyAuthenticationFirstAndStoreErrorSemantics(t *testing.T) {
	p, a, _, sessions, throttle, _ := policyFixture(t)
	throttle.locked = 900 * time.Second
	// A token that verifies always passes; neither checks, clears nor counts lockout.
	if access, e := p.Authorize(policyRequest("valid"), "s"); e != nil || !access.CanInput {
		t.Fatal(access, e)
	}
	if throttle.checks != 0 || throttle.failures != 0 {
		t.Fatal("valid token touched lockout")
	}
	_, e := p.Authorize(policyRequest("wrong"), "s")
	gateStatus(t, e, 429)
	var failure *TerminalGateError
	errors.As(e, &failure)
	if failure.RetryAfter != 900 {
		t.Fatal(failure)
	}
	if throttle.failures != 0 {
		t.Fatal("locked attempt recorded")
	}
	throttle.locked = 0
	_, e = p.Authorize(policyRequest("wrong"), "s")
	gateStatus(t, e, 401)
	if throttle.failures != 1 || throttle.ip.String() != "192.0.2.1" {
		t.Fatal(throttle)
	}
	before := a.calls.Load()
	_, e = p.Authorize(policyRequest(""), "s")
	gateStatus(t, e, 401)
	if a.calls.Load() != before || throttle.failures != 1 {
		t.Fatal("missing credential counted/authenticated")
	}
	a.setError(core.Error{Kind: core.Internal, Detail: "pool down"})
	_, e = p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 503)
	if throttle.failures != 1 {
		t.Fatal("store failure counted")
	}
	if sessions.calls != 1 {
		t.Fatal("rejected authentication queried session")
	}
}
func TestTerminalPolicyOwnerAdminRootAndEditorAxis(t *testing.T) {
	p, a, roles, sessions, throttle, resources := policyFixture(t)
	for _, tt := range []struct {
		name, user                               string
		root, admin, editor, owner, allow, write bool
	}{{"owner-editor", "person", false, false, true, true, true, true}, {"owner-viewer", "person", false, false, false, true, true, false}, {"nonowner-editor", "other", false, false, true, false, false, false}, {"nonowner-admin", "other", false, true, true, false, true, true}, {"root", "root", true, false, true, false, true, true}} {
		t.Run(tt.name, func(t *testing.T) {
			a.resolved.EffectiveUser = identity.User{ID: tt.user, IsRoot: tt.root}
			roles.allowed[auth.Admin] = tt.admin
			roles.allowed[auth.Editor] = tt.editor
			access, e := p.Authorize(policyRequest("valid"), "s")
			if !tt.allow {
				gateStatus(t, e, 403)
			} else if e != nil || access.CanInput != tt.write {
				t.Fatal(access, e)
			}
		})
	}
	if throttle.checks != 0 || throttle.failures != 0 || *resources != 4 {
		t.Fatal("policy boundary changed", throttle, *resources)
	}
	sessions.err = core.Error{Kind: core.NotFound, Detail: "s"}
	_, e := p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 404)
	sessions.err = core.Error{Kind: core.Forbidden, Detail: "lookup"}
	_, e = p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 503)
}
func TestTerminalPolicySharePinOTPBypassMembershipAndAgentLimit(t *testing.T) {
	p, a, roles, sessions, _, _ := policyFixture(t)
	a.resolved.EffectiveUser.ID = "guest"
	roles.allowed = map[auth.Role]bool{}
	for _, role := range []auth.Role{auth.Viewer, auth.Editor, auth.Admin} {
		a.resolved.Scope = &auth.SessionScope{SessionID: "s", Role: role}
		access, e := p.Authorize(policyRequest("valid"), "s")
		if e != nil || access.CanInput != (role == auth.Editor) {
			t.Fatal(role, access, e)
		}
	}
	if len(roles.calls) != 0 {
		t.Fatal("share queried membership")
	}
	a.resolved.Scope.SessionID = "other"
	_, e := p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 403)
	a.resolved.Scope.SessionID = "s"
	a.resolved.Scope.OTPPending = true
	_, e = p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 403)
	a.resolved.Scope = nil
	a.resolved.EffectiveUser.ID = "person"
	a.resolved.MCPOnly = true
	_, e = p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 403)
	a.resolved.MCPOnly = false
	own := "other"
	a.resolved.ManagedSessionID = &own
	_, e = p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 403)
	own = "s"
	roles.allowed[auth.Editor] = true
	for _, meta := range []string{`{"read_only":true}`, `{"read_only":false}`, `{"read_only":"true"}`, `null`} {
		sessions.session.Meta = []byte(meta)
		access, e := p.Authorize(policyRequest("valid"), "s")
		if e != nil || access.CanInput != (meta != `{"read_only":true}`) {
			t.Fatal(meta, access, e)
		}
	}
}
func TestTerminalPolicyLiveRecheckIdentityScopeResourceAndNarrowing(t *testing.T) {
	p, a, roles, sessions, _, _ := policyFixture(t)
	access, e := p.Authorize(policyRequest("valid"), "s")
	if e != nil {
		t.Fatal(e)
	}
	roles.allowed[auth.Editor] = false
	write, e := access.Check(context.Background(), sessions.session)
	if e != nil || write {
		t.Fatal(write, e)
	}
	roles.allowed[auth.Editor] = true
	write, e = access.Check(context.Background(), sessions.session)
	if e != nil || !write {
		t.Fatal("check reports current ability; socket applies permanent &= narrowing", write, e)
	}
	a.resolved.EffectiveUser.ID = "other"
	_, e = access.Check(context.Background(), sessions.session)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Unauthorized {
		t.Fatal(e)
	}
	a.resolved.EffectiveUser.ID = "person"
	a.resolved.Scope = &auth.SessionScope{SessionID: "other", Role: auth.Editor}
	_, e = access.Check(context.Background(), sessions.session)
	if !errors.As(e, &domain) || domain.Kind != core.Unauthorized {
		t.Fatal(e)
	}
	a.resolved.Scope = nil
	p.config.CheckResource = func(context.Context, identity.User, sessionmodel.Session) error {
		return core.Error{Kind: core.Internal, Detail: "store down"}
	}
	_, e = p.Authorize(policyRequest("valid"), "s")
	gateStatus(t, e, 403)
}
