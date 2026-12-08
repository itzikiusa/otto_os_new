package daemon

import (
	"context"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestIntegratedManualUnsupportedMethodsRequireSourceAdmission(t *testing.T) {
	f, root, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	rules := "/api/v1/workspaces/" + ws + "/repo-rules"
	paths := []string{rules, "/api/v1/repo-rules/private", "/api/v1/repo-rules/private/toggle", "/api/v1/findings/private", "/api/v1/findings/private/waive", "/api/v1/findings/private/approve", "/api/v1/findings/private/jira"}
	for _, p := range paths {
		status(t, call(t, f.app.handler, "PUT", p, "", "", nil), 401)
		w := call(t, f.app.handler, "PUT", p, "", root, nil)
		status(t, w, 405)
		if w.Header().Get("Allow") == "" {
			t.Fatal("missing source Allow", p)
		}
	}
	user, token := seedAccount(t, f, "manual-method-member", false)
	if e := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Context, Capability: access.View}, {Feature: access.Git, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	// Unsupported GET needs feature View; HEAD and other methods need Edit.
	status(t, call(t, f.app.handler, "GET", "/api/v1/repo-rules/private/toggle", "", token, nil), 405)
	status(t, call(t, f.app.handler, "HEAD", "/api/v1/repo-rules/private/toggle", "", token, nil), 403)
	status(t, call(t, f.app.handler, "PUT", rules, "", token, nil), 403)
	if e := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Context, Capability: access.Edit}, {Feature: access.Git, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	// Source route_layer runs before 405; workspace/owner checks live in handlers,
	// which method fallback does not call. No additional membership gate is added.
	status(t, call(t, f.app.handler, "PUT", rules, "", token, nil), 405)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/findings/private", "", token, nil), 405)
	if e := f.app.grants.SetGrants(ctx, user.ID, nil); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "PUT", rules, "", token, nil), 403)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/workspaces/scratch/repo-rules", "", root, nil), 404)
	status(t, call(t, f.app.handler, "GET", "/api/v1/health", "", "", nil), 200)
	status(t, call(t, f.app.handler, "PATCH", "/api/v1/settings", "", "", nil), 401)
	actor, e := auth.New(f.store).Authenticate(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		actor         auth.Context
		path, message string
	}{{func() auth.Context { a := actor; a.MCPOnly = true; return a }(), rules, "mcp-restricted"}, {func() auth.Context { a := actor; sid := "private-missing"; a.ManagedSessionID = &sid; return a }(), rules, "read-only"}, {func() auth.Context {
		a := actor
		a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
		return a
	}(), rules, "email-OTP"}, {func() auth.Context { a := actor; a.Scope = &auth.SessionScope{SessionID: "private"}; return a }(), rules, "single session"}, {func() auth.Context { a := actor; sid := "private-missing"; a.ManagedSessionID = &sid; return a }(), "/api/v1/findings/private/approve", "cannot administer"}} {
		body := newUsageStalledBody()
		req := httptest.NewRequest("PUT", tc.path, nil)
		req.Host = "localhost"
		req.RemoteAddr = "127.0.0.1:1234"
		req.Body = body
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, tc.actor))
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, req)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
		usageBodyUntouched(t, body)
		body.Close()
	}
}
