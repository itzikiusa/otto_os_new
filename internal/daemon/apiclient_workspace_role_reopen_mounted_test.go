package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

// TestAPIClientMountedWorkspaceAndRoleScopedReopenFlow closes collection,
// environment (with secret keys), and history reopen as one workspace- and
// role-scoped flow across owner, viewer, non-member, and second workspace.
func TestAPIClientMountedWorkspaceAndRoleScopedReopenFlow(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"reopen":"ok"}`))
	}))
	defer upstream.Close()

	r, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)

	cResp := f.call(h, "POST", f.path("collections"), `{"name":"WS-A Collection"}`)
	if cResp.Code != 200 {
		t.Fatalf("create collection failed: code=%d", cResp.Code)
	}
	var col apiclient.Collection
	if err := json.Unmarshal(cResp.Body.Bytes(), &col); err != nil {
		t.Fatal(err)
	}
	const envSecret = "syn-ws-a-env-secret-never-leaks"
	envPayload, _ := json.Marshal(map[string]any{
		"name":          "Staging",
		"variables":     map[string]any{"base_url": upstream.URL},
		"secret_keys":   []string{"api_key"},
		"secret_values": map[string]string{"api_key": envSecret},
	})
	eResp := f.call(h, "POST", f.path("environments"), string(envPayload))
	if eResp.Code != 200 || bytes.Contains(eResp.Body.Bytes(), []byte(envSecret)) {
		t.Fatalf("create env failed or leaked secret: code=%d", eResp.Code)
	}
	var env apiclient.Environment
	if err := json.Unmarshal(eResp.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if act := f.call(h, "POST", f.path("environments/"+env.ID+"/activate"), `{}`); act.Code != 200 {
		t.Fatalf("activate env failed: code=%d", act.Code)
	}
	rResp := f.call(h, "POST", f.path("requests"), `{"collection_id":"`+col.ID+`","name":"Ping","method":"GET","url":"{{base_url}}/ping"}`)
	if rResp.Code != 200 {
		t.Fatalf("create request failed: code=%d", rResp.Code)
	}
	var req apiclient.Request
	if err := json.Unmarshal(rResp.Body.Bytes(), &req); err != nil {
		t.Fatal(err)
	}
	if run := f.call(h, "POST", f.path("requests/"+req.ID+"/execute"), `{}`); run.Code != 200 {
		t.Fatalf("execute request failed: code=%d", run.Code)
	}

	viewer, err := identity.New(f.store).Create(ctx, "reopen-viewer", "not-used", "reopen-viewer", false)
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
	callAs := func(tok, method, p, body string) *httptest.ResponseRecorder {
		httpReq := httptest.NewRequest(method, p, strings.NewReader(body))
		if body != "" {
			httpReq.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			httpReq.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httpReq)
		return rec
	}
	for _, p := range []string{f.path("collections"), f.path("environments"), f.path("history")} {
		if rec := callAs(viewerTok, "GET", p, ""); rec.Code != 403 {
			t.Fatalf("non-member GET %s expected 403, got %d", p, rec.Code)
		}
	}
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{f.path("collections"), f.path("environments"), f.path("history")} {
		rec := callAs(viewerTok, "GET", p, "")
		if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte(envSecret)) {
			t.Fatalf("member viewer reopen GET %s failed or leaked secret: code=%d", p, rec.Code)
		}
	}
	if rec := callAs(viewerTok, "POST", f.path("collections"), `{"name":"Denied"}`); rec.Code != 403 {
		t.Fatalf("viewer POST collection expected 403, got %d", rec.Code)
	}
	if rec := callAs(viewerTok, "DELETE", f.path("history"), ""); rec.Code != 403 {
		t.Fatalf("viewer DELETE history expected 403, got %d", rec.Code)
	}

	ownerAuth, err := f.tokens.Authenticate(ctx, f.token)
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := workspaces.New(f.store).Create(ctx, "WS-B", t.TempDir(), ownerAuth.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	wsBPath := func(sub string) string { return "/api/v1/workspaces/" + wsB.ID + "/api-client/" + sub }
	for _, sub := range []string{"collections", "environments", "history"} {
		rec := f.call(h, "GET", wsBPath(sub), "")
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Fatalf("WS-B %s leaked WS-A data: code=%d", sub, rec.Code)
		}
	}
}
