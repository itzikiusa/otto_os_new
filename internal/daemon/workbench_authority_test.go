package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/workbench"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func TestIntegratedWorkbenchAuthorityAndAssets(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	base := "/api/v1/workspaces/" + ws + "/workbench"
	viewer, vt := seedAccount(t, f, "workbench-viewer", false)
	if e := workspaces.New(f.store).SetMember(ctx, ws, viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e := f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"/docs", "", vt, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", base+"/docs", "", vt, nil), 403)
	status(t, call(t, f.app.handler, "PUT", base+"/docs", "", vt, nil), 403)
	status(t, call(t, f.app.handler, "POST", base+"/docs", `{`, vt, nil), 403)
	if e := f.app.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", base+"/docs", `{`, vt, nil), 400)
	status(t, call(t, f.app.handler, "POST", base+"/docs", `{"name":"denied"}`, vt, nil), 403)
	if e := workspaces.New(f.store).SetMember(ctx, ws, viewer.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	resp := call(t, f.app.handler, "POST", base+"/docs", `{"name":"private"}`, vt, nil)
	status(t, resp, 201)
	var d workbench.DocFull
	if e := json.Unmarshal(resp.Body.Bytes(), &d); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"/docs/"+d.ID, "", token, nil), 404)
	if e := f.app.grants.SetGrants(ctx, viewer.ID, nil); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"/docs", "", vt, nil), 403)
	resp = call(t, f.app.handler, "POST", base+"/assets", "\x89PNG\r\n\x1a\n", token, nil)
	status(t, resp, 201)
	var asset workbench.Asset
	if e := json.Unmarshal(resp.Body.Bytes(), &asset); e != nil {
		t.Fatal(e)
	}
	got := call(t, f.app.handler, "GET", base+"/assets/"+asset.ID, "", token, nil)
	status(t, got, 200)
	if got.Body.String() != "\x89PNG\r\n\x1a\n" || got.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(got.Header(), got.Body.String())
	}
}
func TestIntegratedWorkbenchCredentialBranchesBeforeBody(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	actor, e := auth.New(f.store).Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		actor   auth.Context
		message string
	}{{func() auth.Context { a := actor; a.MCPOnly = true; return a }(), "mcp-restricted"}, {func() auth.Context { a := actor; sid := "missing"; a.ManagedSessionID = &sid; return a }(), "read-only"}, {func() auth.Context {
		a := actor
		a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
		return a
	}(), "email-OTP"}, {func() auth.Context { a := actor; a.Scope = &auth.SessionScope{SessionID: "private"}; return a }(), "single session"}} {
		body := newUsageStalledBody()
		req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/workbench/docs", nil)
		req.Host = "localhost"
		req.RemoteAddr = "127.0.0.1:1234"
		req.Body = body
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), resolvedFeatureKey{}, tc.actor))
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, req)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.message) {
			t.Fatal(w.Code, w.Body.String())
		}
		usageBodyUntouched(t, body)
		body.Close()
	}
}
func TestIntegratedWorkbenchCloseInterruptsAcceptedBody(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	body := newUsageStalledBody()
	defer body.Close()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/workbench/docs", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no accepted body read")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("close failed to join body")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close returned before request")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/workbench/docs", "", token, nil)
	status(t, w, 503)
}
