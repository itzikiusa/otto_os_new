package accesshttp

import (
	"net/http"
	"strings"
	"testing"

	"otto/internal/auth"
	"otto/internal/core"
)

func TestCredentialGuardPrecedesShareButMCPPrecedesGuard(t *testing.T) {
	f := setup(t)
	sid := "private-managed"
	a := auth.Context{RealUser: f.root, EffectiveUser: f.root, Scope: &auth.SessionScope{}, ManagedSessionID: &sid}
	f.h.o.Resolve = func(*http.Request) (auth.Context, error) { return a, nil }
	called := false
	f.h.o.Guard = func(*http.Request, auth.Context, string) error {
		called = true
		return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only"}
	}
	w := f.call("POST", "/capabilities/batch", `not JSON`, "root")
	if w.Code != 403 || !called || !strings.Contains(w.Body.String(), "this agent session is read-only") {
		t.Fatal(w.Code, w.Body.String(), called)
	}
	a.MCPOnly = true
	called = false
	w = f.call("POST", "/capabilities/batch", `not JSON`, "root")
	if w.Code != 403 || called || !strings.Contains(w.Body.String(), "mcp-restricted token") {
		t.Fatal(w.Code, w.Body.String(), called)
	}
}
func TestHeadSuppressesAuthenticationAndGuardErrorBodies(t *testing.T) {
	f := setup(t)
	w := f.call("HEAD", "/capabilities", "", "")
	if w.Code != 401 || w.Body.Len() != 0 {
		t.Errorf("HEAD authentication %d body=%q", w.Code, w.Body.String())
	}
	f.h.o.Guard = func(*http.Request, auth.Context, string) error { return forbidden("private denial") }
	w = f.call("HEAD", "/capabilities", "", "root")
	if w.Code != 403 || w.Body.Len() != 0 {
		t.Errorf("HEAD guard %d body=%q", w.Code, w.Body.String())
	}
}
func TestEffectiveQueryRetainsSourceFormLossyAndDuplicateOrder(t *testing.T) {
	f := setup(t)
	w := f.call("GET", "/capabilities?child=%ZZ%FF%FF", "", "root")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"child":"%ZZ��"`) {
		t.Error(w.Code, w.Body.String())
	}
	w = f.call("GET", "/capabilities?user_id=a&user_id=b&child=c&child=d", "", "root")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "duplicate field `user_id`") {
		t.Error(w.Code, w.Body.String())
	}
}
