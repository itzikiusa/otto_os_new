package authhttp_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/websocket"
)

type terminalAuthFixture struct{}

func (terminalAuthFixture) Authenticate(_ context.Context, token string) (auth.Context, error) {
	if token != "valid-fixture" {
		return auth.Context{}, core.Error{Kind: core.Unauthorized}
	}
	u := identity.User{ID: "owner"}
	return auth.Context{RealUser: u, EffectiveUser: u}, nil
}

type terminalSessionFixture struct{}

func (terminalSessionFixture) Get(context.Context, string) (sessionmodel.Session, error) {
	return sessionmodel.Session{ID: "session", WorkspaceID: "workspace", CreatedBy: "owner"}, nil
}

type terminalRolesFixture struct{}

func (terminalRolesFixture) Check(context.Context, identity.User, string, auth.Role) error {
	return nil
}
func TestHTTPAndTerminalShareFailuresUseOneBudget(t *testing.T) {
	limits := authhttp.NewLimits(time.Now)
	f := setupWith(t, func(o *authhttp.Options) { o.Limits = limits })
	policy, e := websocket.NewTerminalPolicy(websocket.TerminalPolicyConfig{Authenticator: terminalAuthFixture{}, Roles: terminalRolesFixture{}, Sessions: terminalSessionFixture{}, Throttle: limits, CheckResource: func(context.Context, identity.User, sessionmodel.Session) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	authorize := func(token string) error {
		r := httptest.NewRequest("GET", "http://fixture/ws/term/session", nil)
		r.RemoteAddr = "198.51.100.8:1234"
		r.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, "+token)
		_, e := policy.Authorize(r, "session")
		return e
	}
	for i := 0; i < 5; i++ {
		status(t, f.call(t, "POST", "/api/v1/share/verify", `{"token":"invalid","otp":"000000"}`, ""), 401)
	}
	for i := 0; i < 5; i++ {
		var gate *websocket.TerminalGateError
		if e := authorize("invalid"); !errors.As(e, &gate) || gate.Status != 401 {
			t.Fatal(i, e)
		}
	}
	// The combined tenth failure locks both protocols; neither owns a duplicate tally.
	status(t, f.call(t, "POST", "/api/v1/share/verify", `{"token":"invalid","otp":"000000"}`, ""), 429)
	if e := authorize("valid-fixture"); e != nil {
		t.Fatalf("valid token blocked by failed-attempt lock: %v", e)
	}
	var gate *websocket.TerminalGateError
	if e := authorize("invalid"); !errors.As(e, &gate) || gate.Status != 429 {
		t.Fatal(e)
	}
	// A valid terminal credential must not clear the OTP redemption budget.
	status(t, f.call(t, "POST", "/api/v1/share/verify", `{"token":"invalid","otp":"000000"}`, ""), 429)
	if authhttp.ProcessLimits() != authhttp.ProcessLimits() {
		t.Fatal("process limits recreated")
	}
}
