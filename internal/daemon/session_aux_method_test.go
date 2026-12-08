package daemon

import (
	"context"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestIndependentSessionAuxUnsupportedMethodsRunSourceAdmission(t *testing.T) {
	f := integrated(t, nil)
	_, root := seedAccount(t, f, "aux-method-root", true)
	paths := []string{"/api/v1/sessions/missing/files/browse", "/api/v1/sessions/missing/files/read", "/api/v1/sessions/missing/slash-commands", "/api/v1/sessions/missing/network"}
	for _, p := range paths {
		t.Run(p, func(t *testing.T) {
			status(t, call(t, f.app.handler, "PUT", p, "", "", nil), 401)
			w := call(t, f.app.handler, "PUT", p, "", root, nil)
			status(t, w, 405)
			if w.Header().Get("Allow") != "GET,HEAD" {
				t.Fatal(w.Header())
			}
		})
	}
	u, token := seedAccount(t, f, "aux-method-viewer", false)
	ctx := context.Background()
	if e := f.app.grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}, {Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	for _, p := range paths {
		want := 403
		if strings.HasSuffix(p, "/slash-commands") {
			want = 405
		}
		status(t, call(t, f.app.handler, "PUT", p, "", token, nil), want)
	}
	if e := f.app.grants.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}, {Feature: access.Connections, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	for _, p := range paths {
		status(t, call(t, f.app.handler, "BREW", p, "", token, nil), 405)
	}
	actor, e := auth.New(f.store).Authenticate(ctx, root)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		a         auth.Context
		path, msg string
	}{{func() auth.Context { a := actor; a.MCPOnly = true; return a }(), paths[0], "mcp-restricted"}, {func() auth.Context { a := actor; sid := "missing-readonly"; a.ManagedSessionID = &sid; return a }(), paths[0], "read-only"}, {func() auth.Context {
		a := actor
		a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
		return a
	}(), paths[2], "email-OTP"}, {func() auth.Context { a := actor; a.Scope = &auth.SessionScope{SessionID: "private"}; return a }(), paths[3], "single session"}} {
		body := newUsageStalledBody()
		r := httptest.NewRequest("PUT", tc.path, nil)
		r.Host = "localhost"
		r.RemoteAddr = "127.0.0.1:1234"
		r.Body = body
		r = r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, tc.a))
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.msg) {
			t.Fatal(w.Code, w.Body.String())
		}
		usageBodyUntouched(t, body)
		body.Close()
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/health", "", "", nil), 200)
	status(t, call(t, f.app.handler, "PATCH", "/api/v1/settings", "", "", nil), 401)
	f.app.Close()
	status(t, call(t, f.app.handler, "PUT", paths[0], "", root, nil), 503)
}
