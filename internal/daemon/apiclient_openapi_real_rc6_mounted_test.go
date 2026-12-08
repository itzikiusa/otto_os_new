package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/identity"
	"otto/internal/workspaces"
)

// TestAPIClientMountedRealRC6WorkerOpenAPIAuthFallbackAndEmptyEnv proves the
// ordinary saved-collection GET /openapi HTTP route invokes the real installed
// API v0.9.6-rc.6 worker (8cab78ba) with workerOK>0 (not silent fallback),
// enforces role boundaries before exec (401/403/405 vs viewer/owner 200),
// strips common/case-insensitive credential headers at both worker-pipe and
// native fallback while preserving harmless headers and saved storage, and
// produces byte-identical output with worker enabled vs disabled.
func TestAPIClientMountedRealRC6WorkerOpenAPIAuthFallbackAndEmptyEnv(t *testing.T) {
	activeRoot := os.Getenv("OTTO_TEST_API_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/private/tmp/otto-api-rc6-focus-repack.abc5978d/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "api", "active.json")); err != nil {
		t.Fatalf("pinned rc.6 active root missing: %v", err)
	}
	const (
		markerDaemonEnv = "syn-mounted-env-never-leaks"
		markerBearer    = "syn-mounted-bearer-never-leaks"
		markerAuthHdr   = "syn-mounted-hdr-auth-never-leaks"
		markerAPIKey    = "mock-fixture-apikey-not-a-credential"
		markerAPIKeyLo  = "syn-mounted-hdr-apikey-lo-never-leaks"
		markerProxyAuth = "syn-mounted-hdr-proxy-never-leaks"
		markerCookie    = "syn-mounted-hdr-cookie-never-leaks"
		markerSetCookie = "syn-mounted-hdr-setcookie-never-leaks"
		markerWWWAuth   = "syn-mounted-hdr-wwwauth-never-leaks"
		markerAuthTok   = "syn-mounted-hdr-authtoken-never-leaks"
		markerClientSec = "syn-mounted-hdr-secret-never-leaks"
		markerScript    = "syn-mounted-script-never-leaks"
	)
	t.Setenv("OTTO_TEST_DAEMON_SYNTHETIC_ENV", markerDaemonEnv)

	ctx := context.Background()
	f := newAPIClientHostFixture(t)

	lookupOn := func(k string) (string, bool) {
		if k == envAPIOpenAPIWorker {
			return "1", true
		}
		return "", false
	}
	lookupOff := func(k string) (string, bool) {
		if k == envAPIOpenAPIWorker {
			return "0", true
		}
		return "", false
	}

	realExp := resolveInstalledAPIOpenAPIExporter(activeRoot, lookupOn, 3*time.Second)
	if realExp == nil {
		t.Fatal("expected real rc.6 installed OpenAPI exporter when OTTO_API_OPENAPI_WORKER=1")
	}
	if expOff := resolveInstalledAPIOpenAPIExporter(activeRoot, lookupOff, 3*time.Second); expOff != nil {
		t.Fatal("expected nil OpenAPI exporter (native fallback) when OTTO_API_OPENAPI_WORKER=0")
	}

	var workerCalls, workerOK atomic.Int32
	observedRealExp := func(c context.Context, col apiclient.Collection, reqs []apiclient.Request) (map[string]any, error) {
		workerCalls.Add(1)
		doc, err := realExp(c, col, reqs)
		if err == nil && doc != nil {
			workerOK.Add(1)
		}
		return doc, err
	}

	rOn, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: observedRealExp,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOn.Close() })
	hOn := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOn)

	rOff, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOff.Close() })
	hOff := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOff)

	w := f.call(hOn, "POST", f.path("collections"), `{"name":"Orders RC6"}`)
	if w.Code != 200 {
		t.Fatalf("create collection: %d", w.Code)
	}
	var col apiclient.Collection
	if err := json.Unmarshal(w.Body.Bytes(), &col); err != nil {
		t.Fatal(err)
	}

	reqPayload, err := json.Marshal(map[string]any{
		"collection_id": col.ID,
		"name":          "List Orders",
		"method":        "GET",
		"url":           "https://api.example.test/v1/orders?status=open",
		"headers": []any{
			map[string]any{"key": "X-Trace", "value": "trace-ok", "enabled": true},
			map[string]any{"key": "X-Request-Id", "value": "req-id-ok", "enabled": true},
			map[string]any{"key": "Authorization", "value": "Bearer " + markerAuthHdr, "enabled": true},
			map[string]any{"key": "X-Api-Key", "value": markerAPIKey, "enabled": true},
			map[string]any{"key": "x-api-key", "value": markerAPIKeyLo, "enabled": true},
			map[string]any{"key": "Proxy-Authorization", "value": "Basic " + markerProxyAuth, "enabled": true},
			map[string]any{"key": "Cookie", "value": "sid=" + markerCookie, "enabled": true},
			map[string]any{"key": "Set-Cookie", "value": "sid=" + markerSetCookie, "enabled": true},
			map[string]any{"key": "WWW-Authenticate", "value": "Bearer " + markerWWWAuth, "enabled": true},
			map[string]any{"key": "X-Auth-Token", "value": markerAuthTok, "enabled": true},
			map[string]any{"key": "X-Client-Secret", "value": markerClientSec, "enabled": true},
		},
		"query":     []any{map[string]any{"key": "status", "value": "open", "enabled": true}},
		"body_mode": "none",
		"auth":      map[string]any{"type": "bearer", "token": markerBearer},
		"extras":    map[string]any{"pre_request_script": "// " + markerScript},
	})
	if err != nil {
		t.Fatal(err)
	}
	w = f.call(hOn, "POST", f.path("requests"), string(reqPayload))
	if w.Code != 200 {
		t.Fatalf("create request: %d", w.Code)
	}
	var savedReq apiclient.Request
	if err := json.Unmarshal(w.Body.Bytes(), &savedReq); err != nil {
		t.Fatal(err)
	}
	openapiPath := f.path("collections/" + col.ID + "/openapi")

	// 1. Denied callers must fail BEFORE worker exec (workerCalls stays 0).
	unauthRec := httptest.NewRecorder()
	hOn.ServeHTTP(unauthRec, httptest.NewRequest("GET", openapiPath, nil))
	if unauthRec.Code != 401 || workerCalls.Load() != 0 {
		t.Fatalf("expected 401 unauth before exec, got code=%d calls=%d", unauthRec.Code, workerCalls.Load())
	}
	viewer, err := identity.New(f.store).Create(ctx, "rc6-viewer", "not-used", "rc6-viewer", false)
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
	nonMemberReq := httptest.NewRequest("GET", openapiPath, nil)
	nonMemberReq.Header.Set("Authorization", "Bearer "+viewerTok)
	nonMemberRec := httptest.NewRecorder()
	hOn.ServeHTTP(nonMemberRec, nonMemberReq)
	if nonMemberRec.Code != 403 || workerCalls.Load() != 0 {
		t.Fatalf("expected 403 non-member before exec, got code=%d calls=%d", nonMemberRec.Code, workerCalls.Load())
	}
	postRec := f.call(hOn, "POST", openapiPath, "{}")
	if postRec.Code != 405 || workerCalls.Load() != 0 {
		t.Fatalf("expected 405 POST before exec, got code=%d calls=%d", postRec.Code, workerCalls.Load())
	}

	// 2. Owner GET invokes REAL installed rc.6 worker (workerOK == 1) and matches disabled fallback byte-for-byte.
	gotOn := f.call(hOn, "GET", openapiPath, "")
	if gotOn.Code != 200 || workerOK.Load() != 1 {
		t.Fatalf("worker-on owner GET failed: code=%d workerOK=%d", gotOn.Code, workerOK.Load())
	}
	gotOff := f.call(hOff, "GET", openapiPath, "")
	if gotOff.Code != 200 {
		t.Fatalf("worker-off fallback GET failed: code=%d", gotOff.Code)
	}
	if !bytes.Equal(bytes.TrimSpace(gotOn.Body.Bytes()), bytes.TrimSpace(gotOff.Body.Bytes())) {
		t.Fatal("worker-on and disabled-fallback OpenAPI outputs diverged")
	}
	if !bytes.Contains(gotOn.Body.Bytes(), []byte("X-Trace")) || !bytes.Contains(gotOn.Body.Bytes(), []byte("trace-ok")) ||
		!bytes.Contains(gotOn.Body.Bytes(), []byte("X-Request-Id")) || !bytes.Contains(gotOn.Body.Bytes(), []byte("req-id-ok")) {
		t.Fatal("worker-on OpenAPI response dropped expected harmless headers")
	}
	forbidden := []struct {
		category string
		marker   string
	}{
		{"daemon_env", markerDaemonEnv},
		{"auth_bearer", markerBearer},
		{"header_authorization", markerAuthHdr},
		{"header_x_api_key", markerAPIKey},
		{"header_x_api_key_lower", markerAPIKeyLo},
		{"header_proxy_authorization", markerProxyAuth},
		{"header_cookie", markerCookie},
		{"header_set_cookie", markerSetCookie},
		{"header_www_authenticate", markerWWWAuth},
		{"header_x_auth_token", markerAuthTok},
		{"header_x_client_secret", markerClientSec},
		{"pre_request_script", markerScript},
	}
	for _, item := range forbidden {
		if bytes.Contains(gotOn.Body.Bytes(), []byte(item.marker)) {
			t.Fatalf("worker-on OpenAPI response leaked category=%s", item.category)
		}
		if bytes.Contains(gotOff.Body.Bytes(), []byte(item.marker)) {
			t.Fatalf("worker-off OpenAPI response leaked category=%s", item.category)
		}
	}

	// 3. Saved request storage remains completely intact after OpenAPI export projection.
	readBack := f.call(hOn, "GET", f.path("requests/"+savedReq.ID), "")
	if readBack.Code != 200 {
		t.Fatalf("saved request readback failed: code=%d", readBack.Code)
	}
	var stored apiclient.Request
	if err := json.Unmarshal(readBack.Body.Bytes(), &stored); err != nil {
		t.Fatal(err)
	}
	storedRows, ok := stored.Headers.([]any)
	if !ok || len(storedRows) != 11 {
		t.Fatalf("saved request headers altered after OpenAPI export: count=%d want=11", len(storedRows))
	}
	storedKeys := map[string]bool{}
	for _, row := range storedRows {
		if m, ok := row.(map[string]any); ok {
			if k, ok := m["key"].(string); ok {
				storedKeys[k] = true
			}
		}
	}
	for _, wantKey := range []string{"X-Trace", "X-Request-Id", "X-Api-Key", "x-api-key", "Cookie", "X-Auth-Token"} {
		if !storedKeys[wantKey] {
			t.Fatalf("saved request storage lost header key=%s after OpenAPI export", wantKey)
		}
	}

	// 4. Member viewer GET admitted via real worker (workerOK == 2); viewer POST denied 403 before exec.
	if err := workspaces.New(f.store).SetMember(ctx, f.workspace, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	memberReq := httptest.NewRequest("GET", openapiPath, nil)
	memberReq.Header.Set("Authorization", "Bearer "+viewerTok)
	memberRec := httptest.NewRecorder()
	hOn.ServeHTTP(memberRec, memberReq)
	if memberRec.Code != 200 || workerOK.Load() != 2 || !bytes.Equal(bytes.TrimSpace(memberRec.Body.Bytes()), bytes.TrimSpace(gotOff.Body.Bytes())) {
		t.Fatalf("member viewer GET via real worker failed: code=%d workerOK=%d", memberRec.Code, workerOK.Load())
	}
	viewerPostReq := httptest.NewRequest("POST", openapiPath, nil)
	viewerPostReq.Header.Set("Authorization", "Bearer "+viewerTok)
	viewerPostRec := httptest.NewRecorder()
	hOn.ServeHTTP(viewerPostRec, viewerPostReq)
	if viewerPostRec.Code != 403 || workerCalls.Load() != 2 {
		t.Fatalf("viewer POST must fail 403 before exec: code=%d calls=%d", viewerPostRec.Code, workerCalls.Load())
	}
}
