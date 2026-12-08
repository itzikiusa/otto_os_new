package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func TestIntegratedAPIClientSourceAdmissionOrdering(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	root, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	u, ut := seedAccount(t, f, "admission-ungranted", false)
	if e = workspaces.New(f.store).SetMember(ctx, ws, u.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	v, vt := seedAccount(t, f, "admission-view", false)
	if e = workspaces.New(f.store).SetMember(ctx, ws, v.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e = f.app.grants.SetGrants(ctx, v.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	repo := auth.New(f.store)
	mcp, e := repo.IssueMCPToken(ctx, root.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	session, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "claude", Title: "private no-process", CWD: t.TempDir(), CreatedBy: root.EffectiveUser.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	readonly, _, e := repo.IssueSessionAPIToken(ctx, root.EffectiveUser.ID, session.ID)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := repo.IssueShareToken(ctx, root.EffectiveUser.ID, session.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	otp, _, _, e := repo.IssueShareOTPToken(ctx, root.EffectiveUser.ID, session.ID, auth.Viewer, 3600, nil, "owned-fixture@example.invalid")
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws + "/api-client/"
	scratch := "/api/v1/workspaces/scratch/api-client/requests"
	for _, tc := range []struct {
		name, method, path, token string
		want                      int
	}{
		{"anonymous-allowed-control", "GET", base + "requests", "", 401}, {"root-allowed-control", "GET", base + "requests", token, 200}, {"root-method-control", "BREW", base + "requests", token, 405},
		{"anonymous-method", "BREW", base + "requests", "", 401}, {"anonymous-head-fallback", "HEAD", "/api/v1/api-client/import-curl", "", 401}, {"ungranted-method", "BREW", base + "requests", ut, 403}, {"mcp-method", "BREW", base + "requests", mcp, 403}, {"readonly-method", "BREW", base + "requests", readonly, 403}, {"share-method", "BREW", base + "requests", share, 403}, {"otp-method", "BREW", base + "requests", otp, 403},
		{"view-get-control", "GET", base + "requests", vt, 200}, {"view-head-feature-edit-control", "HEAD", base + "requests", vt, 403},
		{"scratch-anon-control", "GET", scratch, "", 401}, {"scratch-root", "GET", scratch, token, 404}, {"scratch-mcp", "GET", scratch, mcp, 404}, {"scratch-root-method", "BREW", scratch, token, 404}, {"scratch-encoded-head", "HEAD", "/api/v1/workspaces/%73cratch/api-client/requests", token, 404},
		{"invalid-UTF8-anon-method", "BREW", "/api/v1/workspaces/%FF/api-client/requests", "", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := call(t, f.app.handler, tc.method, tc.path, "", tc.token, nil)
			t.Logf("actual App %s %s got %d want %d body=%q", tc.method, tc.path, w.Code, tc.want, w.Body.String())
			if w.Code != tc.want {
				t.Errorf("source admission order: got %d want %d", w.Code, tc.want)
			}
			if tc.want == 401 || tc.want == 403 {
				if w.Header().Get("Allow") != "" {
					t.Error("method fallback header appeared before admission")
				}
			}
			fragments := map[string]string{"mcp-method": "mcp-restricted token", "readonly-method": "this agent session is read-only", "share-method": "share token is scoped", "otp-method": "share requires email-OTP verification", "ungranted-method": "requires api_client:edit"}
			if fragment := fragments[tc.name]; fragment != "" && !strings.Contains(w.Body.String(), fragment) {
				t.Errorf("source denial priority changed: missing %q", fragment)
			}
			if tc.method == "HEAD" && w.Body.Len() != 0 {
				t.Errorf("source raw HEAD body leaked")
			}
			if tc.want == 404 && w.Code == 404 && w.Body.Len() != 0 {
				t.Errorf("source scratch rejection must be empty")
			}
		})
	}
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("test launched a provider")
	}
}
func TestIntegratedAPIClientDeniedFallbackBodyRemainsUntouched(t *testing.T) {
	t.Parallel()
	f, _, ws := workbenchActualFixture(t)
	for _, path := range []string{"/api/v1/workspaces/" + ws + "/api-client/requests", "/api/v1/api-client/import-curl"} {
		body := newUsageStalledBody()
		req := httptest.NewRequest("BREW", path, nil)
		req.Host = "localhost"
		req.RemoteAddr = "127.0.0.1:1234"
		req.Body = body
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, req)
		status(t, w, 401)
		usageBodyUntouched(t, body)
	}
}
func TestIntegratedAPIClientAdmissionRetainsOriginalWriteAndBodyOwnership(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	w := &assistantBlockedWriter{ResponseRecorder: httptest.NewRecorder(), entered: make(chan struct{}), unblock: make(chan struct{})}
	req := httptest.NewRequest("GET", "/api/v1/workspaces/"+ws+"/api-client/requests", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer "+token)
	body := newUsageStalledBody()
	req.Body = body
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(w, req) }()
	defer func() { w.SetWriteDeadline(time.Now()); <-handled }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("real REST list did not reach original writer")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close failed to join original IO")
	}
	select {
	case <-handled:
	default:
		t.Fatal("handler detached from API owner")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("body callback detached")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", req.URL.String(), "", token, nil), 503)
}
