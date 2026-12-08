//go:build otto_apiclient_disabled

package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// TestAPIClientDisabledTagGRPCCompileSeamPreservesAuthSharedExecutorAndSavedData
// runs under -tags otto_apiclient_disabled with ZERO import of
// internal/apiclient/grpc or google.golang.org/grpc. It proves:
//  1. compiled default edition is disabled;
//  2. gRPC, REST, OAuth, Postman, SecureAll, and Stream routes enforce 401/403
//     permissions BEFORE returning 501 feature_disabled;
//  3. shared workflows HTTP executor still executes cleanly against loopback;
//  4. saved SQLite collections/requests remain untouched across disabled calls;
//  5. mounted daemon boot (integrated) succeeds cleanly without eager API sub-runtimes.
func TestAPIClientDisabledTagGRPCCompileSeamPreservesAuthSharedExecutorAndSavedData(t *testing.T) {
	ctx := context.Background()
	if got := resolveAPIClientEdition(nil); got.Enabled {
		t.Fatal("expected otto_apiclient_disabled build tag to default API Client edition to disabled")
	}

	f := newAPIClientHostFixture(t)
	f.allowLocal(t)
	actor, err := f.tokens.Authenticate(ctx, f.token)
	if err != nil {
		t.Fatal(err)
	}

	// Seed a saved collection + request directly via repository to verify saved profile survival.
	repo := apiclient.NewRepository(f.store)
	col, err := repo.SaveCollection(ctx, f.workspace, "", apiclient.UpsertCollection{Name: "Saved Profile Orders"})
	if err != nil {
		t.Fatal(err)
	}
	savedReq, err := repo.SaveRequest(ctx, f.workspace, "", apiclient.UpsertRequest{
		CollectionID: &col.ID,
		Name:         "Saved gRPC Request",
		Method:       "POST",
		URL:          "http://127.0.0.1:1",
		Extras:       map[string]any{"transport": "grpc", "grpc": map[string]any{"method": "/orders.Orders/Get"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	restRT, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	defer restRT.Close()
	grpcRT, err := composeAPIClientGRPC(ctx, f.store, f.tokens, f.policy, restRT, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	defer grpcRT.Close()
	oauthRT, err := composeAPIClientOAuth(ctx, f.store, f.tokens, f.policy, restRT, f.secret, f.guard, apiClientOAuthHostOptions{APIOrigin: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer oauthRT.Close()

	if restRT.scripts != nil || restRT.tunnels != nil || restRT.automations != nil ||
		restRT.stream != nil || restRT.handler != nil || restRT.secureAllHTTP != nil ||
		restRT.postman != nil || restRT.postmanHTTP != nil || restRT.persistentWorker != nil ||
		oauthRT.service != nil || oauthRT.handler != nil {
		t.Fatal("disabled tagged composition unexpectedly constructed eager API sub-runtimes")
	}

	// Shared workflow HTTP core executor works cleanly on loopback peer.
	var peerHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		peerHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer peer.Close()

	via := "workflow"
	resp, err := restRT.executor.ExecuteFor(ctx, f.workspace, apiclient.Actor{
		UserID:     actor.EffectiveUser.ID,
		Agent:      true,
		Provenance: &apiclient.RequestProvenance{Agent: true, Via: &via},
	}, apiclient.ExecuteRequest{
		Method:   "GET",
		URL:      peer.URL + "/health",
		BodyMode: "none",
	})
	if err != nil || resp.Status != 200 || peerHits.Load() != 1 {
		t.Fatalf("shared workflow executor failed under otto_apiclient_disabled: status=%d hits=%d err=%v", resp.Status, peerHits.Load(), err)
	}

	// Viewer role enforces 403 before 501 across gRPC and write endpoints.
	viewer, err := identity.New(f.store).Create(ctx, "disabled-tag-viewer", "not-used", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	viewerTok, err := f.tokens.Issue(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}

	h := dispatchAPIClientOAuth(
		dispatchAPIClientGRPC(
			dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), restRT),
			grpcRT,
		),
		oauthRT,
	)

	callAs := func(tok, method, p, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, p, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, tc := range []struct {
		method, path, body string
		viewerCode         int
	}{
		{"POST", f.path("grpc/describe"), `{"proto":""}`, http.StatusForbidden},
		{"POST", f.path("grpc/reflect"), `{"url":"http://127.0.0.1:1"}`, http.StatusForbidden},
		{"POST", f.path("grpc/invoke"), `{"url":"http://127.0.0.1:1","method":"/orders.Orders/Get"}`, http.StatusForbidden},
		{"GET", f.path("collections"), "", http.StatusNotImplemented},
		{"POST", f.path("collections"), `{"name":"MustNotWrite"}`, http.StatusForbidden},
		{"POST", f.path("oauth2/token"), `{}`, http.StatusForbidden},
		{"POST", f.path("postman/sync"), `{}`, http.StatusForbidden},
		{"POST", f.path("secure-all"), `{}`, http.StatusForbidden},
		{"GET", "/ws/api-client/stream?workspace_id=" + f.workspace, "", http.StatusForbidden},
	} {
		if rec := callAs("", tc.method, tc.path, tc.body); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s unauth expected 401 before 501, got %d", tc.method, tc.path, rec.Code)
		}
		if rec := callAs(viewerTok, tc.method, tc.path, tc.body); rec.Code != tc.viewerCode {
			t.Fatalf("%s %s viewer expected %d, got %d", tc.method, tc.path, tc.viewerCode, rec.Code)
		}
		if rec := callAs(f.token, tc.method, tc.path, tc.body); rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), `"feature_disabled"`) {
			t.Fatalf("%s %s owner expected 501 feature_disabled, got %d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Verify saved collections & gRPC request survived intact without write mutations.
	cols, err := repo.ListCollections(ctx, f.workspace)
	if err != nil || len(cols) != 1 || cols[0].ID != col.ID {
		t.Fatalf("saved collections altered under otto_apiclient_disabled: cols=%+v err=%v", cols, err)
	}
	reqs, err := repo.ListRequests(ctx, f.workspace, &col.ID)
	if err != nil || len(reqs) != 1 || reqs[0].ID != savedReq.ID {
		t.Fatalf("saved requests altered under otto_apiclient_disabled: reqs=%+v err=%v", reqs, err)
	}

	// Full mounted daemon boot under -tags otto_apiclient_disabled works cleanly with workflows borrowing executor.
	mounted := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	if mounted.app.apiClient == nil || mounted.app.apiClient.executor == nil || mounted.app.apiGRPC == nil || mounted.app.workflows == nil {
		t.Fatal("mounted daemon under otto_apiclient_disabled missing apiClient/executor/apiGRPC/workflows")
	}
}
