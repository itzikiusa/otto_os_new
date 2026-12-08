package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/identity"
	framews "otto/internal/websocket"
	"otto/internal/workspaces"
)

func TestAPIClientDisabledEditionStreamSubprotocolAuthAndRoleBoundary(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	r, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		Edition: &apiClientEdition{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)

	viewer, err := identity.New(f.store).Create(ctx, "stream-disabled-viewer", "not-used", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	viewerTok, err := f.tokens.Issue(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}

	nonMemberEditor, err := identity.New(f.store).Create(ctx, "stream-disabled-nonmember", "not-used", "NonMember", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(ctx, nonMemberEditor.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	nonMemberTok, err := f.tokens.Issue(ctx, nonMemberEditor.ID)
	if err != nil {
		t.Fatal(err)
	}

	streamPath := "/ws/api-client/stream?workspace_id=" + f.workspace

	send := func(path, authHeader, subproto string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		if subproto != "" {
			req.Header.Set("Sec-WebSocket-Protocol", subproto)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Unauthenticated and query ?token= must fail with 401 before 501.
	if rec := send(streamPath, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth disabled stream expected 401, got %d", rec.Code)
	}
	if rec := send(streamPath+"&token="+f.token, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("query token disabled stream expected 401, got %d", rec.Code)
	}

	// 2. api_client:view user fails with 403 before 501 for both Authorization and subprotocol.
	if rec := send(streamPath, "Bearer "+viewerTok, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer Bearer disabled stream expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := send(streamPath, "", framews.BearerSubprotocol+", "+viewerTok); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer subprotocol disabled stream expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Non-member with api_client:edit grant fails workspace Editor check with 403 before 501.
	if rec := send(streamPath, "", framews.BearerSubprotocol+", "+nonMemberTok); rec.Code != http.StatusForbidden {
		t.Fatalf("non-member edit-grant disabled stream expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Workspace viewer with api_client:edit grant still fails Editor role check with 403 before 501.
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, nonMemberEditor.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if rec := send(streamPath, "", framews.BearerSubprotocol+", "+nonMemberTok); rec.Code != http.StatusForbidden {
		t.Fatalf("workspace viewer edit-grant disabled stream expected 403, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 5. Authorized owner via browser WebSocket subprotocol fails closed with 501 feature_disabled.
	rec := send(streamPath, "", framews.BearerSubprotocol+", "+f.token)
	if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), `"feature_disabled"`) {
		t.Fatalf("owner subprotocol disabled stream expected 501 feature_disabled, got %d body=%s", rec.Code, rec.Body.String())
	}
}
