//go:build !otto_apiclient_disabled

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/apiclienthttp"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// TestAPIClientEditionBoundaryDefaultPreservingAndFailClosedPreservesSavedData
// proves the default-preserving API Client edition/admission boundary beyond
// OpenAPI: stock default runs ordinary saved REST/gRPC flows unchanged;
// disabled edition enforces auth/role rules first (401/403), fails closed
// (501 feature_disabled) across REST/execute/gRPC/OAuth/OpenAPI/stream with
// zero upstream dials, and preserves every saved collection, request ($secret
// ref), environment, and history row intact upon reopen.
func TestAPIClientEditionBoundaryDefaultPreservingAndFailClosedPreservesSavedData(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	// Verify default edition resolution and env opt-out without mutating global default.
	if got := resolveAPIClientEdition(nil); !got.Enabled {
		t.Fatal("expected default API Client edition to remain enabled")
	}
	t.Setenv(envAPIClientEdition, "disabled")
	if got := resolveAPIClientEdition(nil); got.Enabled {
		t.Fatal("expected OTTO_API_CLIENT_EDITION=disabled to disable API Client edition")
	}
	t.Setenv(envAPIClientEdition, "")
	if got := resolveAPIClientEditionWithEnv(nil, lookupEnvFrom([]string{envAPIClientEdition + "=disabled"})); got.Enabled {
		t.Fatal("expected BootOptions.Environment OTTO_API_CLIENT_EDITION=disabled to disable API Client edition")
	}

	const (
		bearerSecret = "syn-edition-bearer-never-leaks"
		envSecret    = "syn-edition-env-never-leaks"
	)
	var httpHits atomic.Int32
	var authMatches atomic.Int32
	httpPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+bearerSecret {
			authMatches.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer httpPeer.Close()

	var grpcHits atomic.Int32
	grpcLis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	grpcSrv := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, _ grpc.ServerStream) error {
		grpcHits.Add(1)
		return grpcstatus.Error(codes.Unimplemented, "spy")
	}))
	go func() { _ = grpcSrv.Serve(grpcLis) }()
	t.Cleanup(grpcSrv.Stop)

	mountStack := func(ed *apiClientEdition) (http.Handler, func()) {
		restRT, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{Edition: ed})
		if err != nil {
			t.Fatal(err)
		}
		grpcRT, err := composeAPIClientGRPC(ctx, f.store, f.tokens, f.policy, restRT, f.guard)
		if err != nil {
			_ = restRT.Close()
			t.Fatal(err)
		}
		oauthRT, err := composeAPIClientOAuth(ctx, f.store, f.tokens, f.policy, restRT, f.secret, f.guard, apiClientOAuthHostOptions{APIOrigin: "http://127.0.0.1:1"})
		if err != nil {
			_ = grpcRT.Close()
			_ = restRT.Close()
			t.Fatal(err)
		}
		h := dispatchAPIClientOAuth(
			dispatchAPIClientGRPC(
				dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), restRT),
				grpcRT,
			),
			oauthRT,
		)
		return h, func() {
			_ = oauthRT.Close()
			_ = grpcRT.Close()
			_ = restRT.Close()
		}
	}

	// 1. Phase 1 (default enabled): seed collection, REST request with secret ref, gRPC request, env, and 1 history row.
	hEnabled, closeEnabled := mountStack(nil)
	w := f.call(hEnabled, "POST", f.path("collections"), `{"name":"Orders Edition"}`)
	if w.Code != 200 {
		t.Fatalf("create collection failed: code=%d", w.Code)
	}
	var col apiclient.Collection
	if err := json.Unmarshal(w.Body.Bytes(), &col); err != nil {
		t.Fatal(err)
	}
	restPayload, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "Orders REST",
		"method":        "GET",
		"url":           httpPeer.URL + "/v1/orders",
		"body_mode":     "none",
		"auth":          map[string]any{"type": "bearer", "token": bearerSecret},
	})
	w = f.call(hEnabled, "POST", f.path("requests"), string(restPayload))
	if w.Code != 200 || bytes.Contains(w.Body.Bytes(), []byte(bearerSecret)) {
		t.Fatalf("create REST request failed or leaked secret: code=%d", w.Code)
	}
	var restReq apiclient.Request
	if err := json.Unmarshal(w.Body.Bytes(), &restReq); err != nil {
		t.Fatal(err)
	}
	grpcPayload, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "Orders gRPC",
		"method":        "POST",
		"url":           "http://" + grpcLis.Addr().String(),
		"extras":        map[string]any{"transport": "grpc", "grpc": map[string]any{"method": "/orders.Orders/Get"}},
	})
	if w = f.call(hEnabled, "POST", f.path("requests"), string(grpcPayload)); w.Code != 200 {
		t.Fatalf("create gRPC request failed: code=%d", w.Code)
	}
	envPayload, _ := json.Marshal(map[string]any{
		"name":          "Staging",
		"variables":     map[string]any{"base": httpPeer.URL},
		"secret_keys":   []string{"api_key"},
		"secret_values": map[string]string{"api_key": envSecret},
	})
	if w = f.call(hEnabled, "POST", f.path("environments"), string(envPayload)); w.Code != 200 {
		t.Fatalf("create env failed: code=%d", w.Code)
	}
	if w = f.call(hEnabled, "POST", f.path("requests/"+restReq.ID+"/execute"), `{}`); w.Code != 200 || httpHits.Load() != 1 || authMatches.Load() != 1 {
		t.Fatalf("positive control REST execute failed: code=%d hits=%d auth=%d", w.Code, httpHits.Load(), authMatches.Load())
	}
	const protoSrc = `syntax = "proto3"; package orders; message Req { string id = 1; } message Resp { string ok = 1; } service Orders { rpc Get(Req) returns (Resp); }`
	descBody, _ := json.Marshal(map[string]any{"proto": protoSrc})
	if w = f.call(hEnabled, "POST", f.path("grpc/describe"), string(descBody)); w.Code != 200 {
		t.Fatalf("positive control gRPC describe failed: code=%d", w.Code)
	}
	closeEnabled()

	// Seed a viewer user (initially non-member, then workspace viewer) to prove auth/role rules precede 501.
	viewer, err := identity.New(f.store).Create(ctx, "edition-viewer", "not-used", "edition-viewer", false)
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
	callAs := func(h http.Handler, tok, method, p, body string) *httptest.ResponseRecorder {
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

	// 2. Phase 2 (disabled edition) over exact same store: auth/role rules first, then fail-closed 501, zero dials, zero writes.
	hDisabled, closeDisabled := mountStack(&apiClientEdition{Enabled: false})
	for _, tc := range []struct{ method, path, body string }{
		{"GET", f.path("collections"), ""},
		{"POST", f.path("requests/" + restReq.ID + "/execute"), `{}`},
		{"POST", f.path("grpc/invoke"), `{"url":"http://` + grpcLis.Addr().String() + `","method":"/orders.Orders/Get"}`},
		{"GET", f.path("collections/" + col.ID + "/openapi"), ""},
		{"POST", "/api/v1/api-client/import-curl", `{"curl":"curl https://example.test"}`},
		{"POST", f.path("postman/sync"), `{}`},
		{"POST", f.path("secure-all"), `{}`},
		{"POST", f.path("oauth2/token"), `{}`},
		{"GET", f.path("oauth2/flows/flow-1"), ""},
		{"GET", f.path("cookies"), ""},
		{"GET", f.path("automation-runs"), ""},
		{"GET", f.path("responses/resp-1/raw"), ""},
		{"GET", "/ws/api-client/stream", ""},
		{"GET", "/ws/api-client/stream?workspace_id=" + f.workspace, ""},
	} {
		if rec := callAs(hDisabled, "", tc.method, tc.path, tc.body); rec.Code != 401 {
			t.Fatalf("disabled %s %s unauth expected 401 before 501, got %d", tc.method, tc.path, rec.Code)
		}
	}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", f.path("collections"), ""},
		{"POST", f.path("requests/" + restReq.ID + "/execute"), `{}`},
		{"POST", f.path("grpc/reflect"), `{"url":"http://` + grpcLis.Addr().String() + `"}`},
	} {
		if rec := callAs(hDisabled, viewerTok, tc.method, tc.path, tc.body); rec.Code != 403 {
			t.Fatalf("disabled %s %s non-member expected 403 before 501, got %d", tc.method, tc.path, rec.Code)
		}
	}
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"DELETE", f.path("collections/" + col.ID), ""},
		{"DELETE", f.path("history"), ""},
		{"POST", f.path("requests/" + restReq.ID + "/execute"), `{}`},
		{"POST", f.path("grpc/invoke"), `{"url":"http://` + grpcLis.Addr().String() + `","method":"/orders.Orders/Get"}`},
		{"GET", f.path("cookies"), ""},
		{"GET", f.path("automation-runs"), ""},
		{"GET", f.path("automation-runs/run-1"), ""},
		{"GET", f.path("responses/resp-1/raw"), ""},
		{"GET", f.path("oauth2/flows/flow-1"), ""},
		{"POST", "/api/v1/api-client/import-curl", `{"curl":"curl https://example.test"}`},
		{"POST", f.path("postman/sync"), `{}`},
		{"POST", f.path("secure-all"), `{}`},
		{"POST", f.path("oauth2/token"), `{}`},
		{"GET", "/ws/api-client/stream?workspace_id=" + f.workspace, ""},
	} {
		if rec := callAs(hDisabled, viewerTok, tc.method, tc.path, tc.body); rec.Code != 403 {
			t.Fatalf("disabled %s %s viewer write/exec/editor-read expected 403 before 501, got %d", tc.method, tc.path, rec.Code)
		}
	}
	// Non-member with api_client:edit must still get 403 on /ws/api-client/stream?workspace_id=...
	editorOutsider, err := identity.New(f.store).Create(ctx, "edition-editor-outsider", "not-used", "edition-editor-outsider", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(ctx, editorOutsider.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	outsiderTok, err := f.tokens.Issue(ctx, editorOutsider.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, useSubprotocol := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/ws/api-client/stream?workspace_id="+f.workspace, nil)
		if useSubprotocol {
			req.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, "+outsiderTok)
		} else {
			req.Header.Set("Authorization", "Bearer "+outsiderTok)
		}
		rec := httptest.NewRecorder()
		hDisabled.ServeHTTP(rec, req)
		if rec.Code != 403 {
			t.Fatalf("disabled stream non-member (subprotocol=%v) expected 403 before 501, got %d", useSubprotocol, rec.Code)
		}
	}
	// Authenticated owner via WebSocket subprotocol fails closed with 501 feature_disabled.
	wsOwnerReq := httptest.NewRequest("GET", "/ws/api-client/stream?workspace_id="+f.workspace, nil)
	wsOwnerReq.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, "+f.token)
	wsOwnerRec := httptest.NewRecorder()
	hDisabled.ServeHTTP(wsOwnerRec, wsOwnerReq)
	if wsOwnerRec.Code != http.StatusNotImplemented || !strings.Contains(wsOwnerRec.Body.String(), `"feature_disabled"`) {
		t.Fatalf("disabled stream owner via subprotocol expected 501 feature_disabled, got code=%d body=%s", wsOwnerRec.Code, wsOwnerRec.Body.String())
	}

	// Authorized owner fails closed with 501 feature_disabled across every API Client surface.
	for _, tc := range []struct{ method, path, body string }{
		{"GET", f.path("collections"), ""},
		{"POST", f.path("collections"), `{"name":"MustNotWrite"}`},
		{"DELETE", f.path("collections/" + col.ID), ""},
		{"POST", f.path("requests/" + restReq.ID + "/execute"), `{}`},
		{"GET", f.path("collections/" + col.ID + "/openapi"), ""},
		{"POST", "/api/v1/api-client/import-curl", `{"curl":"curl https://example.test"}`},
		{"POST", f.path("postman/sync"), `{}`},
		{"POST", f.path("secure-all"), `{}`},
		{"POST", f.path("grpc/describe"), string(descBody)},
		{"POST", f.path("grpc/reflect"), `{"url":"http://` + grpcLis.Addr().String() + `"}`},
		{"POST", f.path("grpc/invoke"), `{"url":"http://` + grpcLis.Addr().String() + `","method":"/orders.Orders/Get"}`},
		{"POST", f.path("oauth2/authorize"), `{}`},
		{"POST", f.path("oauth2/token"), `{}`},
		{"GET", f.path("oauth2/flows/flow-1"), ""},
		{"GET", f.path("cookies"), ""},
		{"GET", f.path("automation-runs"), ""},
		{"GET", f.path("responses/resp-1/raw"), ""},
		{"DELETE", f.path("history"), ""},
		{"GET", "/ws/api-client/stream", ""},
		{"GET", "/ws/api-client/stream?workspace_id=" + f.workspace, ""},
		{"GET", "/api/v1/api-client/oauth2/callback", ""},
	} {
		rec := f.call(hDisabled, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), `"feature_disabled"`) {
			t.Fatalf("disabled %s %s expected 501 feature_disabled, got code=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if httpHits.Load() != 1 || grpcHits.Load() != 0 {
		t.Fatalf("disabled edition dialed upstream peers: httpHits=%d grpcHits=%d", httpHits.Load(), grpcHits.Load())
	}
	closeDisabled()

	// 3. Phase 3 (re-enable default edition) over exact same store: all saved collections, requests ($secret ref), envs, and history remain intact.
	hReopened, closeReopened := mountStack(nil)
	defer closeReopened()
	colsAfter := f.call(hReopened, "GET", f.path("collections"), "")
	if colsAfter.Code != 200 || !strings.Contains(colsAfter.Body.String(), "Orders Edition") || strings.Contains(colsAfter.Body.String(), "MustNotWrite") {
		t.Fatalf("saved collections altered across disabled edition: code=%d", colsAfter.Code)
	}
	reqsAfter := f.call(hReopened, "GET", f.path("requests"), "")
	if reqsAfter.Code != 200 || !strings.Contains(reqsAfter.Body.String(), "Orders REST") || !strings.Contains(reqsAfter.Body.String(), "Orders gRPC") {
		t.Fatalf("saved requests lost across disabled edition: code=%d", reqsAfter.Code)
	}
	rbRest := f.call(hReopened, "GET", f.path("requests/"+restReq.ID), "")
	if rbRest.Code != 200 || bytes.Contains(rbRest.Body.Bytes(), []byte(bearerSecret)) || !strings.Contains(rbRest.Body.String(), "$secret") {
		t.Fatalf("saved REST encrypted secret ref lost/leaked across disabled edition: code=%d", rbRest.Code)
	}
	envsAfter := f.call(hReopened, "GET", f.path("environments"), "")
	if envsAfter.Code != 200 || !strings.Contains(envsAfter.Body.String(), "Staging") || bytes.Contains(envsAfter.Body.Bytes(), []byte(envSecret)) {
		t.Fatalf("saved env lost or leaked secret across disabled edition: code=%d", envsAfter.Code)
	}
	histAfter := f.call(hReopened, "GET", f.path("history"), "")
	if histAfter.Code != 200 {
		t.Fatalf("history read failed after reopen: code=%d", histAfter.Code)
	}
	var histRows []map[string]any
	if err := json.Unmarshal(histAfter.Body.Bytes(), &histRows); err != nil || len(histRows) != 1 {
		t.Fatalf("saved history altered across disabled edition: count=%d err=%v", len(histRows), err)
	}
	// Replay proves encrypted bearer secret blob still decrypts intact after disabled round-trip.
	if replay := f.call(hReopened, "POST", f.path("requests/"+restReq.ID+"/execute"), `{}`); replay.Code != 200 || httpHits.Load() != 2 || authMatches.Load() != 2 {
		t.Fatalf("reopen replay after disabled edition failed: code=%d hits=%d auth=%d", replay.Code, httpHits.Load(), authMatches.Load())
	}
}

// TestAPIClientDisabledEditionExcludesEagerSubRuntimesAndWorkersWhilePreservingSharedWorkflowExecutor
// is the causal Tier-1 runtime-exclusion witness: before the Tier-1 fix,
// disabled composition eagerly created scripts, tunnels, automations, stream,
// REST/secure-all/postman handlers, gRPC engine/handler, OAuth service/handler,
// and retained an explicit PersistentWorker. After the Tier-1 fix, disabled
// edition excludes all 10 feature sub-runtimes and closes/drops any worker
// while keeping (1) ordinary enabled API routes unchanged, (2) the shared
// workflows HTTP executor working, (3) 401/403 permissions-before-501 refusal,
// and (4) full mounted boot with OTTO_API_CLIENT_EDITION=disabled clean.
func TestAPIClientDisabledEditionExcludesEagerSubRuntimesAndWorkersWhilePreservingSharedWorkflowExecutor(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	actor, err := f.tokens.Authenticate(ctx, f.token)
	if err != nil {
		t.Fatal(err)
	}

	var wfPeerHits atomic.Int32
	wfPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		wfPeerHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"workflow_shared_http_core":true}`))
	}))
	defer wfPeer.Close()

	// Create a synthetic script helper binary path so pre-split eager script runner creation is observable.
	fakeScriptBin := filepath.Join(t.TempDir(), "fake-script-helper")
	if err := os.WriteFile(fakeScriptBin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	// Pass an explicit PersistentWorker alongside Edition=disabled to prove disabled composition closes & drops it.
	orphanWorker := apiclienthttp.NewPersistentPackageWorkerSession(t.TempDir(), time.Second, time.Second)
	defer orphanWorker.Close()

	disabledREST, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		ScriptWorkerPath: fakeScriptBin,
		PersistentWorker: orphanWorker,
		Edition:          &apiClientEdition{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer disabledREST.Close()
	disabledGRPC, err := composeAPIClientGRPC(ctx, f.store, f.tokens, f.policy, disabledREST, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	defer disabledGRPC.Close()
	disabledOAuth, err := composeAPIClientOAuth(ctx, f.store, f.tokens, f.policy, disabledREST, f.secret, f.guard, apiClientOAuthHostOptions{APIOrigin: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer disabledOAuth.Close()

	// 1. Disabled edition must NOT eagerly construct API feature sub-runtimes or retain workers.
	if disabledREST.scripts != nil || disabledREST.tunnels != nil || disabledREST.automations != nil ||
		disabledREST.stream != nil || disabledREST.handler != nil || disabledREST.secureAllHTTP != nil ||
		disabledREST.postman != nil || disabledREST.postmanHTTP != nil || disabledREST.persistentWorker != nil {
		t.Fatalf("disabled REST runtime eagerly constructed sub-runtimes: scripts=%v tunnels=%v automations=%v stream=%v handler=%v secureAll=%v postman=%v postmanHTTP=%v worker=%v",
			disabledREST.scripts != nil, disabledREST.tunnels != nil, disabledREST.automations != nil,
			disabledREST.stream != nil, disabledREST.handler != nil, disabledREST.secureAllHTTP != nil,
			disabledREST.postman != nil, disabledREST.postmanHTTP != nil, disabledREST.persistentWorker != nil)
	}
	if disabledGRPC.engine != nil || disabledGRPC.handler != nil {
		t.Fatalf("disabled gRPC runtime eagerly constructed engine=%v handler=%v", disabledGRPC.engine != nil, disabledGRPC.handler != nil)
	}
	if disabledOAuth.service != nil || disabledOAuth.handler != nil {
		t.Fatalf("disabled OAuth runtime eagerly constructed service=%v handler=%v", disabledOAuth.service != nil, disabledOAuth.handler != nil)
	}
	if _, err := orphanWorker.Exchange(ctx, []byte(`{"version":1,"input":{}}`+"\n")); err == nil {
		t.Fatal("expected persistent worker passed into disabled composeAPIClient to be closed")
	}

	// 2. Shared workflows HTTP executor remains live and functional in disabled edition.
	if disabledREST.executor == nil || disabledREST.disabledHTTP == nil {
		t.Fatalf("disabled edition must preserve shared executor=%v and disabledHTTP=%v", disabledREST.executor != nil, disabledREST.disabledHTTP != nil)
	}
	via := "workflow"
	resp, err := disabledREST.executor.ExecuteFor(ctx, f.workspace, apiclient.Actor{
		UserID:     actor.EffectiveUser.ID,
		Agent:      true,
		Provenance: &apiclient.RequestProvenance{Agent: true, Via: &via},
	}, apiclient.ExecuteRequest{
		Method:   "GET",
		URL:      wfPeer.URL + "/ping",
		BodyMode: "none",
	})
	if err != nil || resp.Status != 200 || wfPeerHits.Load() != 1 {
		t.Fatalf("shared workflow HTTP executor failed in disabled edition: status=%d hits=%d err=%v", resp.Status, wfPeerHits.Load(), err)
	}

	// 3. Permissions-before-refusal (401 -> 501 feature_disabled) still holds across REST, gRPC, OAuth, Postman, SecureAll, Stream.
	hDisabled := dispatchAPIClientOAuth(
		dispatchAPIClientGRPC(
			dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), disabledREST),
			disabledGRPC,
		),
		disabledOAuth,
	)
	for _, tc := range []struct{ method, path, body string }{
		{"GET", f.path("collections"), ""},
		{"POST", f.path("grpc/invoke"), `{}`},
		{"POST", f.path("oauth2/token"), `{}`},
		{"POST", f.path("postman/sync"), `{}`},
		{"POST", f.path("secure-all"), `{}`},
		{"GET", "/ws/api-client/stream?workspace_id=" + f.workspace, ""},
	} {
		unauth := httptest.NewRecorder()
		hDisabled.ServeHTTP(unauth, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if unauth.Code != http.StatusUnauthorized {
			t.Fatalf("disabled %s %s unauth expected 401 before 501, got %d", tc.method, tc.path, unauth.Code)
		}
		ownerRec := f.call(hDisabled, tc.method, tc.path, tc.body)
		if ownerRec.Code != http.StatusNotImplemented || !strings.Contains(ownerRec.Body.String(), `"feature_disabled"`) {
			t.Fatalf("disabled %s %s owner expected 501 feature_disabled, got %d body=%s", tc.method, tc.path, ownerRec.Code, ownerRec.Body.String())
		}
	}

	// 4. Default enabled composition still constructs all ordinary API sub-runtimes and keeps persistentWorker nil (default OFF).
	enabledREST, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer enabledREST.Close()
	enabledGRPC, err := composeAPIClientGRPC(ctx, f.store, f.tokens, f.policy, enabledREST, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	defer enabledGRPC.Close()
	enabledOAuth, err := composeAPIClientOAuth(ctx, f.store, f.tokens, f.policy, enabledREST, f.secret, f.guard, apiClientOAuthHostOptions{APIOrigin: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer enabledOAuth.Close()
	if enabledREST.tunnels == nil || enabledREST.automations == nil || enabledREST.stream == nil ||
		enabledREST.handler == nil || enabledREST.secureAllHTTP == nil || enabledREST.postman == nil ||
		enabledREST.postmanHTTP == nil || enabledGRPC.engine == nil || enabledGRPC.handler == nil ||
		enabledOAuth.service == nil || enabledOAuth.handler == nil {
		t.Fatal("default enabled composition unexpectedly skipped ordinary API sub-runtimes")
	}
	if enabledREST.persistentWorker != nil {
		t.Fatal("default enabled composition must keep persistentWorker nil (default OFF)")
	}

	// 5. Full mounted daemon boot with OTTO_API_CLIENT_EDITION=disabled + worker toggles=1 excludes all sub-runtimes & workers while workflows boots cleanly.
	mounted := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.Environment = []string{
			"OTTO_API_CLIENT_EDITION=disabled",
			"OTTO_API_WORKER_PERSISTENT=1",
			"OTTO_API_OPENAPI_WORKER=1",
			"OTTO_API_AUTOMATION_STEP_WORKER=1",
			"OTTO_API_CURL_IMPORT_WORKER=1",
		}
	})
	if mounted.app.apiClient == nil || mounted.app.apiClient.executor == nil || mounted.app.workflows == nil {
		t.Fatal("disabled mounted daemon must retain shared apiClient.executor and workflows")
	}
	if mounted.app.apiClient.scripts != nil || mounted.app.apiClient.tunnels != nil ||
		mounted.app.apiClient.automations != nil || mounted.app.apiClient.stream != nil ||
		mounted.app.apiClient.handler != nil || mounted.app.apiClient.secureAllHTTP != nil ||
		mounted.app.apiClient.postman != nil || mounted.app.apiClient.postmanHTTP != nil ||
		mounted.app.apiClient.persistentWorker != nil ||
		mounted.app.apiGRPC.engine != nil || mounted.app.apiGRPC.handler != nil ||
		mounted.app.apiOAuth.service != nil || mounted.app.apiOAuth.handler != nil {
		t.Fatal("mounted daemon with OTTO_API_CLIENT_EDITION=disabled eagerly constructed API sub-runtimes or worker")
	}
}
