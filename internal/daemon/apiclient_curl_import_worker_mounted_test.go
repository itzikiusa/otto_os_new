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
	"otto/internal/apiclienthttp"
	"otto/internal/identity"
)

// TestAPIClientMountedCurlImportWorkerFakeRealAuthNoNetworkAndDisabled proves
// the mounted /api/v1/api-client/import-curl worker seam preserves:
//   - opt-in toggle semantics (OTTO_API_CURL_IMPORT_WORKER=1; default nil/off)
//   - host 401/403/405 admission BEFORE invoking the worker
//   - exact typed ParsedCurl parity between worker-on and native host fallback
//   - zero outbound network calls during parse steps
//   - zero stored secret mutations or credential leakage to worker pipes
//   - disabled edition 401/403 -> 501 feature_disabled fail-closed boundary
func TestAPIClientMountedCurlImportWorkerFakeRealAuthNoNetworkAndDisabled(t *testing.T) {
	const (
		savedBearerSecret = "syn-saved-curl-bearer-never-touched"
		inlineCredSecret  = "syn-inline-curl-secret-never-piped"
	)

	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	// Synthetic loopback server whose URL appears in imported curl commands.
	// Import-curl is strictly parse-only and must NEVER dial this peer.
	var peerHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		peerHits.Add(1)
		w.WriteHeader(200)
	}))
	defer peer.Close()

	// Seed a saved request with an encrypted bearer secret to prove import-curl
	// never mutates or leaks stored secrets.
	seedReqBody, _ := json.Marshal(map[string]any{
		"name":      "Saved Orders",
		"method":    "GET",
		"url":       peer.URL + "/v1/orders",
		"body_mode": "none",
		"auth":      map[string]any{"type": "bearer", "token": savedBearerSecret},
	})

	var fakeCalls atomic.Int32
	fakeImporter := apiclienthttp.NewProtocolCurlImporter(func(_ context.Context, frame []byte) ([]byte, error) {
		fakeCalls.Add(1)
		if strings.Contains(string(frame), inlineCredSecret) || strings.Contains(string(frame), savedBearerSecret) {
			t.Error("secret crossed curl-import worker pipe")
		}
		var req struct {
			Version int `json:"version"`
			Input   struct {
				Op   string `json:"op"`
				Curl string `json:"curl"`
			} `json:"input"`
		}
		if err := json.Unmarshal(frame, &req); err != nil {
			return nil, err
		}
		if req.Version != 1 || req.Input.Op != "curl-import" {
			return []byte(`{"version":1,"error":"unexpected op"}` + "\n"), nil
		}
		parsed, err := apiclient.ParseCurl(req.Input.Curl)
		if err != nil {
			return []byte(`{"version":1,"output":{"parsed":null}}` + "\n"), nil
		}
		reply, _ := json.Marshal(map[string]any{"version": 1, "output": map[string]any{"parsed": parsed}})
		return append(reply, '\n'), nil
	})

	rOn, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{CurlImporter: fakeImporter})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOn.Close() })
	hOn := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOn)

	rOff, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{CurlImporter: nil})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOff.Close() })
	hOff := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOff)

	wSeed := f.call(hOn, "POST", f.path("requests"), string(seedReqBody))
	if wSeed.Code != http.StatusOK {
		t.Fatalf("seed saved request failed: %d", wSeed.Code)
	}
	var saved apiclient.Request
	if err := json.Unmarshal(wSeed.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	safeCmd := `curl -X POST "` + peer.URL + `/v1/orders?page=1" -H "X-Trace: trace-ok" --json '{"order":{"id":"ord-42"}}'`
	safePayload, _ := json.Marshal(map[string]string{"curl": safeCmd})

	// 1. Auth/grant/method boundaries run BEFORE curl importer (fakeCalls stays 0).
	unauthRec := httptest.NewRecorder()
	hOn.ServeHTTP(unauthRec, httptest.NewRequest("POST", "/api/v1/api-client/import-curl", strings.NewReader(string(safePayload))))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth import-curl, got %d", unauthRec.Code)
	}

	ungranted, err := identity.New(f.store).Create(ctx, "curl-ungranted", "not-used", "curl-ungranted", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.policy.grants.SetGrants(ctx, ungranted.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ungrantedTok, err := f.tokens.Issue(ctx, ungranted.ID)
	if err != nil {
		t.Fatal(err)
	}
	ugReq := httptest.NewRequest("POST", "/api/v1/api-client/import-curl", strings.NewReader(string(safePayload)))
	ugReq.Header.Set("Authorization", "Bearer "+ungrantedTok)
	ugReq.Header.Set("Content-Type", "application/json")
	ugRec := httptest.NewRecorder()
	hOn.ServeHTTP(ugRec, ugReq)
	if ugRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 view-only grant on POST import-curl, got %d", ugRec.Code)
	}

	wMethod := f.call(hOn, "GET", "/api/v1/api-client/import-curl", "")
	if wMethod.Code != http.StatusMethodNotAllowed || !strings.Contains(wMethod.Header().Get("Allow"), "POST") {
		t.Fatalf("expected 405 Allow: POST on GET import-curl, got %d allow=%q", wMethod.Code, wMethod.Header().Get("Allow"))
	}
	if fakeCalls.Load() != 0 || peerHits.Load() != 0 {
		t.Fatalf("denied/invalid requests reached worker or network: fakeCalls=%d peerHits=%d", fakeCalls.Load(), peerHits.Load())
	}

	// 2. Authorized safe import invokes worker once and matches native baseline byte-for-byte with 0 network dials.
	wOn := f.call(hOn, "POST", "/api/v1/api-client/import-curl", string(safePayload))
	wOff := f.call(hOff, "POST", "/api/v1/api-client/import-curl", string(safePayload))
	if wOn.Code != http.StatusOK || wOff.Code != http.StatusOK {
		t.Fatalf("expected 200 on safe curl import: on=%d off=%d", wOn.Code, wOff.Code)
	}
	if wOn.Body.String() != wOff.Body.String() {
		t.Fatalf("mounted worker-on vs native-off diverged:\non:  %s\noff: %s", wOn.Body.String(), wOff.Body.String())
	}
	if fakeCalls.Load() != 1 || peerHits.Load() != 0 {
		t.Fatalf("unexpected worker/network counts: fakeCalls=%d peerHits=%d", fakeCalls.Load(), peerHits.Load())
	}

	// 3. Credential-bearing curl input falls back to host natively (0 additional worker calls).
	credPayload, _ := json.Marshal(map[string]string{
		"curl": `curl -H "Authorization: Bearer ` + inlineCredSecret + `" ` + peer.URL + `/v1/orders`,
	})
	wCred := f.call(hOn, "POST", "/api/v1/api-client/import-curl", string(credPayload))
	if wCred.Code != http.StatusOK {
		t.Fatalf("expected 200 on credential curl import via host fallback, got %d", wCred.Code)
	}
	if fakeCalls.Load() != 1 || peerHits.Load() != 0 {
		t.Fatalf("credential curl input reached worker or network: fakeCalls=%d peerHits=%d", fakeCalls.Load(), peerHits.Load())
	}

	// 4. Stored request + encrypted $secret ref remain intact and unmodified.
	wReadback := f.call(hOn, "GET", f.path("requests/"+saved.ID), "")
	if wReadback.Code != http.StatusOK || strings.Contains(wReadback.Body.String(), savedBearerSecret) || !strings.Contains(wReadback.Body.String(), `"$secret":"otto.api.request.`+saved.ID+`"`) {
		t.Fatalf("saved request secret ref altered or leaked: code=%d", wReadback.Code)
	}

	// 5. Disabled API Client edition enforces 401/403 -> 501 feature_disabled BEFORE worker exec.
	rDis, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		CurlImporter: fakeImporter,
		Edition:      &apiClientEdition{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rDis.Close() })
	hDis := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rDis)

	disUnauth := httptest.NewRecorder()
	hDis.ServeHTTP(disUnauth, httptest.NewRequest("POST", "/api/v1/api-client/import-curl", strings.NewReader(string(safePayload))))
	if disUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("disabled edition unauth import-curl expected 401, got %d", disUnauth.Code)
	}
	disOwner := f.call(hDis, "POST", "/api/v1/api-client/import-curl", string(safePayload))
	if disOwner.Code != http.StatusNotImplemented || !strings.Contains(disOwner.Body.String(), `"feature_disabled"`) {
		t.Fatalf("disabled edition owner import-curl expected 501 feature_disabled, got %d", disOwner.Code)
	}
	if fakeCalls.Load() != 1 || peerHits.Load() != 0 {
		t.Fatalf("disabled edition invoked worker or network: fakeCalls=%d peerHits=%d", fakeCalls.Load(), peerHits.Load())
	}

	// 6. Toggle resolver + optional real pinned rc.6 worker mounted witness.
	activeRoot := os.Getenv("OTTO_TEST_API_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/private/tmp/otto-api-rc6-focus-repack.abc5978d/generated/active"
	}
	lookupOff := func(k string) (string, bool) {
		if k == envAPICurlImportWorker {
			return "0", true
		}
		return "", false
	}
	if resolveInstalledAPICurlImporter(activeRoot, lookupOff, 3*time.Second) != nil {
		t.Fatal("expected nil curl importer when OTTO_API_CURL_IMPORT_WORKER=0")
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "api", "active.json")); err == nil {
		lookupOn := func(k string) (string, bool) {
			if k == envAPICurlImportWorker {
				return "1", true
			}
			return "", false
		}
		realImp := resolveInstalledAPICurlImporter(activeRoot, lookupOn, 3*time.Second)
		if realImp == nil {
			t.Fatal("expected resolved rc.6 curl importer when OTTO_API_CURL_IMPORT_WORKER=1")
		}
		rReal, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{CurlImporter: realImp})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rReal.Close() })
		hReal := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rReal)
		wReal := f.call(hReal, "POST", "/api/v1/api-client/import-curl", string(safePayload))
		if wReal.Code != http.StatusOK || wReal.Body.String() != wOff.Body.String() || peerHits.Load() != 0 {
			t.Fatalf("real rc.6 mounted curl-import parity failed: code=%d peerHits=%d", wReal.Code, peerHits.Load())
		}
	}
}
