package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

// TestAPIClientMountedProjectionAuthCookieImportWitnessOnStagedPackage closes
// the ordinary API projection (/overview, /requests/summaries, /history/summaries,
// /collections/{id}/openapi) together with saved auth, per-user cookie jar, and
// curl-import authority boundaries on the exact staged all-21 rc.6 API package.
func TestAPIClientMountedProjectionAuthCookieImportWitnessOnStagedPackage(t *testing.T) {
	activeRoot := os.Getenv("OTTO_TEST_API_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/private/tmp/otto-git-rc6-lazy-wip-repack.405e2982/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "api", "active.json")); err != nil {
		activeRoot = "/private/tmp/otto-api-rc6-focus-repack.abc5978d/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "api", "active.json")); err != nil {
		t.Skip("staged rc.6 active root absent:", err)
	}

	const (
		bearerSecret     = "syn-proj-bearer-never-leaks"
		apiKeySecret     = "syn-proj-apikey-never-leaks"
		reqCookieSecret  = "syn-proj-reqcookie-never-leaks"
		respCookieSecret = "syn-proj-setcookie-jar-only"
		envSecretVal     = "syn-proj-envsecret-never-leaks"
		inlineImportAuth = "syn-proj-inline-curl-never-piped"
		daemonEnvMarker  = "syn-proj-daemon-env-never-leaks"
	)
	t.Setenv("OTTO_TEST_DAEMON_SYNTHETIC_ENV", daemonEnvMarker)

	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	ownerAuth, err := f.tokens.Authenticate(ctx, f.token)
	if err != nil {
		t.Fatal(err)
	}
	wsB, err := workspaces.New(f.store).Create(ctx, "Projection WS B", t.TempDir(), ownerAuth.EffectiveUser.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Create distinct roles: non-member (with view grant), workspace viewer, second workspace editor.
	nonMember, err := identity.New(f.store).Create(ctx, "proj-nonmember", "not-used", "NonMember", false)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := identity.New(f.store).Create(ctx, "proj-viewer", "not-used", "Viewer", false)
	if err != nil {
		t.Fatal(err)
	}
	otherEditor, err := identity.New(f.store).Create(ctx, "proj-editor2", "not-used", "Editor2", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		id  string
		cap access.Capability
	}{
		{nonMember.ID, access.View},
		{viewer.ID, access.View},
		{otherEditor.ID, access.Edit},
	} {
		if err := f.policy.grants.SetGrants(ctx, u.id, []access.Grant{{Feature: access.ApiClient, Capability: u.cap}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, otherEditor.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	nonMemberTok, err := f.tokens.Issue(ctx, nonMember.ID)
	if err != nil {
		t.Fatal(err)
	}
	viewerTok, err := f.tokens.Issue(ctx, viewer.ID)
	if err != nil {
		t.Fatal(err)
	}
	editor2Tok, err := f.tokens.Issue(ctx, otherEditor.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Private synthetic loopback peer returning Set-Cookie + harmless header.
	var peerHits, authMatches, apiKeyMatches atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+bearerSecret {
			authMatches.Add(1)
		}
		if r.Header.Get("X-Api-Key") == apiKeySecret {
			apiKeyMatches.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Trace", "trace-ok")
		w.Header().Set("Set-Cookie", "sid="+respCookieSecret+"; Path=/; HttpOnly")
		_, _ = w.Write([]byte(`{"order":{"id":"ord-77","status":"ok"}}`))
	}))
	defer peer.Close()

	// Resolve all three attested rc.6 worker seams from the exact staged package.
	lookupAllOn := func(k string) (string, bool) {
		switch k {
		case envAPIOpenAPIWorker, envAPIAutomationStepWorker, envAPICurlImportWorker:
			return "1", true
		default:
			return "", false
		}
	}
	realOpenAPI := resolveInstalledAPIOpenAPIExporter(activeRoot, lookupAllOn, 3*time.Second)
	realStep := resolveInstalledAPIAutomationStepEvaluator(activeRoot, lookupAllOn, 3*time.Second)
	realCurl := resolveInstalledAPICurlImporter(activeRoot, lookupAllOn, 3*time.Second)
	if realOpenAPI == nil || realStep == nil || realCurl == nil {
		t.Fatalf("expected all 3 staged rc.6 worker seams resolved: openapi=%v step=%v curl=%v", realOpenAPI != nil, realStep != nil, realCurl != nil)
	}

	var curlWorkerCalls, openAPIWorkerCalls atomic.Int32
	observedCurl := func(c context.Context, raw string) (apiclient.ParsedCurl, error) {
		curlWorkerCalls.Add(1)
		return realCurl(c, raw)
	}
	observedOpenAPI := func(c context.Context, col apiclient.Collection, reqs []apiclient.Request) (map[string]any, error) {
		openAPIWorkerCalls.Add(1)
		return realOpenAPI(c, col, reqs)
	}

	rOn, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: observedOpenAPI,
		StepEvaluator:   realStep,
		CurlImporter:    observedCurl,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOn.Close() })
	hOn := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOn)

	rOff, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOff.Close() })
	hOff := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOff)

	callAs := func(h http.Handler, method, path, tok, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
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

	// 1. Import authority witness on exact staged rc.6 package (before seeding imported request).
	safeCurlCmd := `curl -X POST "` + peer.URL + `/v1/imported?page=1" -H "X-Trace: trace-ok" --json '{"imported":true}'`
	safeCurlPayload, _ := json.Marshal(map[string]string{"curl": safeCurlCmd})
	if got := callAs(hOn, "POST", "/api/v1/api-client/import-curl", "", string(safeCurlPayload)); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauth import-curl expected 401, got %d", got.Code)
	}
	if got := callAs(hOn, "POST", "/api/v1/api-client/import-curl", viewerTok, string(safeCurlPayload)); got.Code != http.StatusForbidden {
		t.Fatalf("view-only import-curl expected 403, got %d", got.Code)
	}
	if got := callAs(hOn, "GET", "/api/v1/api-client/import-curl", f.token, ""); got.Code != http.StatusMethodNotAllowed || !strings.Contains(got.Header().Get("Allow"), "POST") {
		t.Fatalf("GET import-curl expected 405 Allow: POST, got %d", got.Code)
	}
	if curlWorkerCalls.Load() != 0 || peerHits.Load() != 0 {
		t.Fatalf("denied import-curl calls reached worker or peer: worker=%d peer=%d", curlWorkerCalls.Load(), peerHits.Load())
	}

	wImpOn := callAs(hOn, "POST", "/api/v1/api-client/import-curl", f.token, string(safeCurlPayload))
	wImpOff := callAs(hOff, "POST", "/api/v1/api-client/import-curl", f.token, string(safeCurlPayload))
	if wImpOn.Code != http.StatusOK || wImpOff.Code != http.StatusOK || wImpOn.Body.String() != wImpOff.Body.String() {
		t.Fatalf("staged rc.6 curl-import parity failed: on=(%d) off=(%d)", wImpOn.Code, wImpOff.Code)
	}
	if curlWorkerCalls.Load() != 1 || peerHits.Load() != 0 {
		t.Fatalf("safe curl-import causality mismatch: worker=%d peer=%d", curlWorkerCalls.Load(), peerHits.Load())
	}
	var parsedCurl apiclient.ParsedCurl
	if err := json.Unmarshal(wImpOn.Body.Bytes(), &parsedCurl); err != nil {
		t.Fatal(err)
	}

	// Credential-bearing curl import declines pre-exec inside realCurl and succeeds natively on host.
	credCurlPayload, _ := json.Marshal(map[string]string{
		"curl": `curl -H "Authorization: Bearer ` + inlineImportAuth + `" -b "sid=` + reqCookieSecret + `" ` + peer.URL + `/v1/private`,
	})
	wCredImp := callAs(hOn, "POST", "/api/v1/api-client/import-curl", f.token, string(credCurlPayload))
	if wCredImp.Code != http.StatusOK || peerHits.Load() != 0 {
		t.Fatalf("credential curl-import host fallback failed: code=%d peer=%d", wCredImp.Code, peerHits.Load())
	}

	// 2. Seed collection, active secret environment, saved auth REST request, and imported request.
	wCol := f.call(hOn, "POST", f.path("collections"), `{"name":"Orders Projection"}`)
	if wCol.Code != http.StatusOK {
		t.Fatalf("create collection failed: %d", wCol.Code)
	}
	var col apiclient.Collection
	if err := json.Unmarshal(wCol.Body.Bytes(), &col); err != nil {
		t.Fatal(err)
	}

	envBody, _ := json.Marshal(map[string]any{
		"name":          "Prod Secret Env",
		"variables":     map[string]any{"base_host": peer.URL},
		"secret_keys":   []string{"api_secret"},
		"secret_values": map[string]string{"api_secret": envSecretVal},
	})
	if wEnv := f.call(hOn, "POST", f.path("environments"), string(envBody)); wEnv.Code != http.StatusOK {
		t.Fatalf("create env failed: %d", wEnv.Code)
	}

	savedReqBody, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "Orders Auth REST",
		"method":        "GET",
		"url":           peer.URL + "/v1/orders",
		"headers": []any{
			map[string]any{"key": "X-Trace", "value": "trace-ok", "enabled": true},
			map[string]any{"key": "X-Api-Key", "value": apiKeySecret, "enabled": true},
			map[string]any{"key": "Cookie", "value": "sid=" + reqCookieSecret, "enabled": true},
		},
		"body_mode": "none",
		"auth":      map[string]any{"type": "bearer", "token": bearerSecret},
	})
	wReq := f.call(hOn, "POST", f.path("requests"), string(savedReqBody))
	if wReq.Code != http.StatusOK {
		t.Fatalf("create saved request failed: %d", wReq.Code)
	}
	var savedReq apiclient.Request
	if err := json.Unmarshal(wReq.Body.Bytes(), &savedReq); err != nil {
		t.Fatal(err)
	}

	importedSaveBody, _ := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "Imported From Curl",
		"method":        parsedCurl.Method,
		"url":           parsedCurl.URL,
		"headers":       parsedCurl.Headers,
		"query":         parsedCurl.Query,
		"body_mode":     parsedCurl.BodyMode,
		"body":          parsedCurl.Body,
		"auth":          parsedCurl.Auth,
	})
	if wImpSave := f.call(hOn, "POST", f.path("requests"), string(importedSaveBody)); wImpSave.Code != http.StatusOK {
		t.Fatalf("save imported curl request failed: %d", wImpSave.Code)
	}

	// 3. Execute saved request once -> verify auth delivery, cookie jar capture, and redacted history.
	wExec := f.call(hOn, "POST", f.path("requests/"+savedReq.ID+"/execute"), `{}`)
	if wExec.Code != http.StatusOK || peerHits.Load() != 1 || authMatches.Load() != 1 || apiKeyMatches.Load() != 1 {
		t.Fatalf("saved execute failed: code=%d hits=%d auth=%d apikey=%d", wExec.Code, peerHits.Load(), authMatches.Load(), apiKeyMatches.Load())
	}

	// Cookie jar authority: 401 unauth, 403 non-member, 403 viewer (Editor required!), empty for editor2 & wsB, populated+clearable for owner.
	cookiesPath := f.path("cookies")
	if got := callAs(hOn, "GET", cookiesPath, "", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET cookies expected 401, got %d", got.Code)
	}
	if got := callAs(hOn, "GET", cookiesPath, nonMemberTok, ""); got.Code != http.StatusForbidden {
		t.Fatalf("non-member GET cookies expected 403, got %d", got.Code)
	}
	if got := callAs(hOn, "GET", cookiesPath, viewerTok, ""); got.Code != http.StatusForbidden {
		t.Fatalf("viewer GET cookies expected 403 (Editor required), got %d", got.Code)
	}
	if got := callAs(hOn, "GET", cookiesPath, editor2Tok, ""); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != "[]" {
		t.Fatalf("second editor leaked owner cookie jar: code=%d body=%s", got.Code, got.Body.String())
	}
	if got := callAs(hOn, "GET", "/api/v1/workspaces/"+wsB.ID+"/api-client/cookies", f.token, ""); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != "[]" {
		t.Fatalf("workspace B leaked workspace A cookie jar: code=%d", got.Code)
	}
	wOwnerCookies := f.call(hOn, "GET", cookiesPath, "")
	if wOwnerCookies.Code != http.StatusOK || !strings.Contains(wOwnerCookies.Body.String(), `"sid"`) {
		t.Fatalf("owner cookie jar missing captured sid cookie: code=%d", wOwnerCookies.Code)
	}
	if wDelCookies := f.call(hOn, "DELETE", cookiesPath, ""); wDelCookies.Code != http.StatusNoContent {
		t.Fatalf("owner DELETE cookies expected 204, got %d", wDelCookies.Code)
	}
	if wAfterDel := f.call(hOn, "GET", cookiesPath, ""); wAfterDel.Code != http.StatusOK || strings.TrimSpace(wAfterDel.Body.String()) != "[]" {
		t.Fatalf("owner cookies not cleared after DELETE: code=%d", wAfterDel.Code)
	}

	// 4. Ordinary API projection (/overview, /requests/summaries, /history/summaries, /openapi) + authority + zero secret leaks.
	overviewPath := f.path("overview")
	if got := callAs(hOn, "GET", overviewPath, "", ""); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauth overview expected 401, got %d", got.Code)
	}
	if got := callAs(hOn, "GET", overviewPath, nonMemberTok, ""); got.Code != http.StatusForbidden {
		t.Fatalf("non-member overview expected 403, got %d", got.Code)
	}
	wViewerOv := callAs(hOn, "GET", overviewPath, viewerTok, "")
	wOwnerOv := f.call(hOn, "GET", overviewPath, "")
	if wViewerOv.Code != http.StatusOK || wOwnerOv.Code != http.StatusOK {
		t.Fatalf("overview read failed: viewer=%d owner=%d", wViewerOv.Code, wOwnerOv.Code)
	}
	var ov apiclient.Overview
	if err := json.Unmarshal(wOwnerOv.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	if len(ov.Collections) != 1 || len(ov.Requests) != 2 || len(ov.Environments) != 1 {
		t.Fatalf("unexpected overview counts: cols=%d reqs=%d envs=%d", len(ov.Collections), len(ov.Requests), len(ov.Environments))
	}
	wFilteredOv := f.call(hOn, "GET", overviewPath+"?kind=requests&q=imported&collection_id="+col.ID, "")
	var filtOv apiclient.Overview
	if wFilteredOv.Code != http.StatusOK || json.Unmarshal(wFilteredOv.Body.Bytes(), &filtOv) != nil || len(filtOv.Requests) != 1 || len(filtOv.Environments) != 0 {
		t.Fatalf("filtered overview projection mismatch: code=%d reqs=%d envs=%d", wFilteredOv.Code, len(filtOv.Requests), len(filtOv.Environments))
	}
	wWsBOv := callAs(hOn, "GET", "/api/v1/workspaces/"+wsB.ID+"/api-client/overview", f.token, "")
	var wsBOv apiclient.Overview
	if wWsBOv.Code != http.StatusOK || json.Unmarshal(wWsBOv.Body.Bytes(), &wsBOv) != nil || len(wsBOv.Requests) != 0 || len(wsBOv.Collections) != 0 {
		t.Fatalf("workspace B overview leaked workspace A projection: code=%d", wWsBOv.Code)
	}

	// OpenAPI export via staged rc.6 worker matches native baseline byte-for-byte with 0 secret leaks.
	openAPIPath := f.path("collections/" + col.ID + "/openapi")
	wOAPIOn := f.call(hOn, "GET", openAPIPath, "")
	wOAPIOff := f.call(hOff, "GET", openAPIPath, "")
	if wOAPIOn.Code != http.StatusOK || wOAPIOff.Code != http.StatusOK || wOAPIOn.Body.String() != wOAPIOff.Body.String() || openAPIWorkerCalls.Load() != 1 {
		t.Fatalf("staged rc.6 OpenAPI parity failed: on=%d off=%d calls=%d", wOAPIOn.Code, wOAPIOff.Code, openAPIWorkerCalls.Load())
	}

	// Assert ZERO secret leakage across overview (owner + viewer), summaries, OpenAPI, and history list+detail.
	wReqSum := f.call(hOn, "GET", f.path("requests/summaries"), "")
	wHistSum := f.call(hOn, "GET", f.path("history/summaries"), "")
	wHistList := f.call(hOn, "GET", f.path("history"), "")
	var histRows []map[string]any
	if wHistList.Code != http.StatusOK || json.Unmarshal(wHistList.Body.Bytes(), &histRows) != nil || len(histRows) != 1 {
		t.Fatalf("expected 1 retained history row: code=%d len=%d", wHistList.Code, len(histRows))
	}
	hid, _ := histRows[0]["id"].(string)
	wHistDet := f.call(hOn, "GET", f.path("history/"+hid), "")
	if wHistDet.Code != http.StatusOK {
		t.Fatalf("history detail failed: %d", wHistDet.Code)
	}
	allMarkers := []struct{ cat, val string }{
		{"bearer", bearerSecret},
		{"api_key", apiKeySecret},
		{"req_cookie", reqCookieSecret},
		{"resp_set_cookie", respCookieSecret},
		{"env_secret", envSecretVal},
		{"inline_import_auth", inlineImportAuth},
		{"daemon_env", daemonEnvMarker},
	}
	for _, surface := range []struct {
		name string
		body string
	}{
		{"overview_owner", wOwnerOv.Body.String()},
		{"overview_viewer", wViewerOv.Body.String()},
		{"requests_summaries", wReqSum.Body.String()},
		{"history_summaries", wHistSum.Body.String()},
		{"history_list", wHistList.Body.String()},
		{"history_detail", wHistDet.Body.String()},
		{"openapi_rc6", wOAPIOn.Body.String()},
	} {
		for _, m := range allMarkers {
			if strings.Contains(surface.body, m.val) {
				t.Fatalf("surface %s leaked secret category=%s", surface.name, m.cat)
			}
		}
	}
	// Saved request owner readback keeps encrypted $secret marker intact.
	wReqRB := f.call(hOn, "GET", f.path("requests/"+savedReq.ID), "")
	if wReqRB.Code != http.StatusOK || strings.Contains(wReqRB.Body.String(), bearerSecret) || !strings.Contains(wReqRB.Body.String(), `"$secret":"otto.api.request.`+savedReq.ID+`"`) {
		t.Fatalf("saved request encrypted $secret ref altered or leaked: code=%d", wReqRB.Code)
	}

	// 5. Disabled edition fail-closed boundary (401/403 before 501) across projection/cookies/import/openapi.
	rDis, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: observedOpenAPI,
		CurlImporter:    observedCurl,
		Edition:         &apiClientEdition{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rDis.Close() })
	hDis := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rDis)

	for _, ep := range []struct {
		method, path, body string
	}{
		{"GET", overviewPath, ""},
		{"GET", cookiesPath, ""},
		{"GET", openAPIPath, ""},
		{"POST", "/api/v1/api-client/import-curl", string(safeCurlPayload)},
	} {
		if got := callAs(hDis, ep.method, ep.path, "", ep.body); got.Code != http.StatusUnauthorized {
			t.Fatalf("disabled edition unauth %s %s expected 401, got %d", ep.method, ep.path, got.Code)
		}
		if got := callAs(hDis, ep.method, ep.path, f.token, ep.body); got.Code != http.StatusNotImplemented || !strings.Contains(got.Body.String(), `"feature_disabled"`) {
			t.Fatalf("disabled edition owner %s %s expected 501 feature_disabled, got %d", ep.method, ep.path, got.Code)
		}
	}
	if peerHits.Load() != 1 || openAPIWorkerCalls.Load() != 1 {
		t.Fatalf("disabled edition unexpectedly executed peer or worker: peer=%d openapi=%d", peerHits.Load(), openAPIWorkerCalls.Load())
	}
}
