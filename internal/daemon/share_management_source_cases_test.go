package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/workspaces"
	"testing"
)

func TestSourceMountedViewerShareCannotReachNonSessionRoutes(t *testing.T) {
	f := newShareSourceMountedFixture(t)
	token := f.share(t, auth.Viewer)
	// Source's global connections route exists only in its middleware test router.
	// Reuse the actual generic feature admission wrapper around the same test stub.
	synthetic := sourceConnectionsScopeMiddlewareFixture(t, f)
	status(t, call(t, synthetic, "GET", "/api/v1/connections", "", f.token, nil), 200)
	status(t, call(t, f.f.app.handler, "GET", "/api/v1/connections", "", token, nil), 404)
	actual := "/api/v1/workspaces/" + f.workspaceID + "/connections"
	status(t, call(t, f.f.app.handler, "GET", actual, "", f.token, nil), 200)
	status(t, call(t, f.f.app.handler, "GET", actual, "", token, nil), 403)
	for _, v := range []struct{ name, method, path string }{
		{"GET_usage_summary", http.MethodGet, "/api/v1/usage/summary"},
		{"GET_users", http.MethodGet, "/api/v1/users"},
		{"GET_connections", http.MethodGet, "/api/v1/connections"},
		{"POST_shared_session_restart", http.MethodPost, "/api/v1/sessions/" + f.session.ID + "/restart"},
	} {
		t.Run(v.name, func(t *testing.T) {
			handler := f.f.app.handler
			if v.path == "/api/v1/connections" {
				handler = synthetic
			}
			status(t, call(t, handler, v.method, v.path, "", token, nil), 403)
		})
	}
}
func TestSourceMountedEditorShareStillBoundedToOneSession(t *testing.T) {
	f := newShareSourceMountedFixture(t)
	token := f.share(t, auth.Editor)
	// Both actual rows exist, so a missing-row404 cannot masquerade as a scope denial.
	status(t, call(t, f.f.app.handler, "GET", "/api/v1/sessions/"+f.other.ID, "", f.token, nil), 200)
	for _, v := range []struct{ name, method, path string }{
		{"GET_other_session", http.MethodGet, "/api/v1/sessions/" + f.other.ID},
		{"POST_other_session_input", http.MethodPost, "/api/v1/sessions/" + f.other.ID + "/input"},
		{"GET_workspace_sessions", http.MethodGet, "/api/v1/workspaces/" + f.workspaceID + "/sessions"},
		{"POST_shared_session_restart", http.MethodPost, "/api/v1/sessions/" + f.session.ID + "/restart"},
		{"DELETE_shared_session", http.MethodDelete, "/api/v1/sessions/" + f.session.ID},
		{"GET_usage_summary", http.MethodGet, "/api/v1/usage/summary"},
		{"GET_users", http.MethodGet, "/api/v1/users"},
	} {
		t.Run(v.name, func(t *testing.T) { status(t, call(t, f.f.app.handler, v.method, v.path, "", token, nil), 403) })
	}
}
func TestSourceMountedNormalRootTokenUnaffected(t *testing.T) {
	f := newShareSourceMountedFixture(t)
	a, e := auth.New(f.f.store).Authenticate(context.Background(), f.token)
	if e != nil {
		t.Fatal(e)
	}
	if a.Scope != nil {
		t.Fatal("normal token must be unscoped", a.Scope)
	}
	if !a.EffectiveUser.IsRoot {
		t.Fatal("normal root token keeps root")
	}
	for _, tc := range []struct{ name, path string }{
		{"GET_shared_session", "/api/v1/sessions/" + f.session.ID},
		{"GET_workspace_sessions", "/api/v1/workspaces/" + f.workspaceID + "/sessions"},
		{"GET_users", "/api/v1/users"},
	} {
		path := tc.path
		t.Run(tc.name, func(t *testing.T) { status(t, call(t, f.f.app.handler, "GET", path, "", f.token, nil), 200) })
	}
}

func TestSourceMountedShareFeatureAxisAndSelfOwnedExemptions(t *testing.T) {
	f := newShareSourceMountedFixture(t)
	ctx := context.Background()
	user, token := seedAccount(t, f.f, "source-share-nonroot-admin", false)
	if e := workspaces.New(f.f.store).SetMember(ctx, f.workspaceID, user.ID, workspaces.Admin); e != nil {
		t.Fatal(e)
	}
	grants := f.f.app.grants
	if e := grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/sessions/" + f.session.ID
	status(t, call(t, f.f.app.handler, "GET", base+"/shares", "", token, nil), 200)
	status(t, call(t, f.f.app.handler, "POST", base+"/share", `{"role":"viewer"}`, token, nil), 403)
	// Router method admission remains independent from the pure feature decision.
	status(t, call(t, f.f.app.handler, "POST", base+"/shares", "", token, nil), 405)
	if e := grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.f.app.handler, "POST", base+"/share", `{"role":"viewer"}`, token, nil)
	status(t, w, 200)
	var response struct {
		Info auth.ShareInfo `json:"info"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &response); e != nil {
		t.Fatal(e)
	}
	if e := grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.None}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.f.app.handler, "GET", base+"/shares", "", token, nil), 403)
	status(t, call(t, f.f.app.handler, "DELETE", "/api/v1/auth/shares/"+response.Info.ID, "", token, nil), 204)
	status(t, call(t, f.f.app.handler, "GET", "/api/v1/auth/shares", "", token, nil), 200)
	status(t, call(t, f.f.app.handler, "POST", "/api/v1/auth/shares/revoke-all", "", token, nil), 204)
}
