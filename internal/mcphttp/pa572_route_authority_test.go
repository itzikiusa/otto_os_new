package mcphttp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
)

func TestPA572MCPRouteAuthoritySeparatesAdministrationFromDispatch(t *testing.T) {
	f := newFixture(t)
	t.Run("explicit feature grant when root is withheld", func(t *testing.T) {
		testPA572MCPFeatureGrantCeiling(t, f)
	})
	// Distinguish the route-level human requirement from merely lacking an
	// explicit capability. These tests exercise admission only.
	root := identity.User{ID: "root", IsRoot: true}
	if err := f.handler.grants.SetGrants(t.Context(), root.ID, []access.Grant{{Feature: access.Mcp, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	control := &Handler{options: Options{Guard: func(*http.Request, auth.Context, string) error { return nil }}, grants: f.handler.grants}
	outward := &Handler{options: control.options, grants: control.grants, outward: &OutwardOptions{}}
	person := auth.Context{RealUser: root, EffectiveUser: root}
	session := "fixture-session"
	agent := person
	agent.ManagedSessionID = &session
	for _, tc := range []struct {
		handler *Handler
		method  string
		path    string
	}{
		{control, http.MethodPost, "/mcp/policies"},
		{control, http.MethodPatch, "/mcp/policies/{id}"},
		{control, http.MethodDelete, "/mcp/policies/{id}"},
		{control, http.MethodPost, "/mcp/policies/import"},
		{control, http.MethodPatch, "/mcp/tools/{tool_id}"},
		{control, http.MethodPut, "/workspaces/{wid}/mcp/allowlist"},
		{outward, http.MethodPost, "/mcp/tokens"},
		{outward, http.MethodDelete, "/mcp/tokens/{id}"},
		{outward, http.MethodPost, "/mcp/tokens/{id}/rotate"},
		{outward, http.MethodPatch, "/mcp/otto-server"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/", nil)
			if err := tc.handler.authorize(r, person, "/api/v1"+tc.path); err != nil {
				t.Fatalf("person refused: %v", err)
			}
			r = httptest.NewRequest(tc.method, "/", nil)
			var refusal core.Error
			if err := tc.handler.authorize(r, agent, "/api/v1"+tc.path); !errors.As(err, &refusal) || refusal.Kind != core.Forbidden {
				t.Fatalf("administration requires a person, got %v", err)
			}
		})
	}

	if err := control.authorize(httptest.NewRequest(http.MethodPost, "/", nil), agent, "/api/v1/mcp/policies/evaluate"); err != nil {
		t.Fatalf("authorized policy preview refused: %v", err)
	}
	if err := outward.authorize(httptest.NewRequest(http.MethodGet, "/", nil), agent, "/api/v1/mcp/otto-server/enabled"); err != nil {
		t.Fatalf("managed enabled lookup refused: %v", err)
	}
	viewer := identity.User{ID: "viewer"}
	unprivileged := auth.Context{RealUser: viewer, EffectiveUser: viewer, ManagedSessionID: &session}
	if err := outward.authorize(httptest.NewRequest(http.MethodPost, "/", nil), unprivileged, "/api/v1/mcp/otto-tools/invoke"); err != nil {
		t.Fatalf("managed credential could not reach its governed dispatcher: %v", err)
	}
}

// The request adapters own the privileged ceiling. The stricter grant lookup
// still honors a deliberately delegated capability for otherwise eligible calls.
func testPA572MCPFeatureGrantCeiling(t *testing.T, f *fixture) {
	t.Helper()
	grants := f.handler.grants.WithCache(access.NewGrantCache())
	control := &Handler{options: Options{Guard: func(*http.Request, auth.Context, string) error { return nil }}, grants: grants}
	outward := &Handler{options: control.options, grants: grants, outward: &OutwardOptions{}}
	root := identity.User{ID: "root", IsRoot: true}
	person := auth.Context{RealUser: root, EffectiveUser: root}
	managed := person
	session := "fixture-session"
	managed.ManagedSessionID = &session
	preview := func(a auth.Context) error {
		return control.authorize(httptest.NewRequest(http.MethodPost, "/", nil), a, "/api/v1/mcp/policies/evaluate")
	}
	assertForbidden := func(err error) {
		t.Helper()
		var refusal core.Error
		if !errors.As(err, &refusal) || refusal.Kind != core.Forbidden {
			t.Fatalf("expected explicit MCP capability to be required, got %v", err)
		}
	}
	if err := preview(person); err != nil {
		t.Fatalf("human root refused: %v", err)
	}
	assertForbidden(preview(managed))

	// A bound credential may enter ordinary invocation without a separate MCP
	// feature grant. These requests only test admission; they send no work.
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if err := outward.authorize(r, managed, "/api/v1/mcp/gateway/invoke"); err != nil {
		t.Fatalf("managed gateway admission refused: %v", err)
	}
	if err := outward.requireMCPFeature(r.Context(), managed, access.Edit, "requires mcp:edit"); err != nil {
		t.Fatalf("ordinary managed Edit capability refused: %v", err)
	}

	const attach = "/api/v1/workspaces/{wid}/mcp/session-attach"
	r = httptest.NewRequest(http.MethodPatch, "/", nil)
	if err := outward.authorize(r, managed, attach); err != nil {
		t.Fatalf("ordinary Edit gate refused: %v", err)
	}
	assertForbidden(outward.requireMCPFeature(r.Context(), managed, access.Admin, "requires mcp:admin"))
	if err := grants.SetGrants(t.Context(), root.ID, []access.Grant{{Feature: access.Mcp, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	assertForbidden(outward.requireMCPFeature(r.Context(), managed, access.Admin, "requires mcp:admin"))
	assertForbidden(preview(managed))

	if err := grants.SetGrants(t.Context(), root.ID, []access.Grant{{Feature: access.Mcp, Capability: access.Admin}}); err != nil {
		t.Fatal(err)
	}
	if err := preview(managed); err != nil {
		t.Fatalf("explicit MCP Admin refused on eligible policy preview: %v", err)
	}
}
