package daemon

import (
	"bytes"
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

// TestAPIClientMountedRealRC6WorkerAutomationStepAuthDisabledAndFallback proves
// that the attested installed rc.6 API worker (op="automation-step") executes
// saved automation assertions & chained extractions under OTTO_API_AUTOMATION_STEP_WORKER=1
// while keeping HTTP sends, auth/credentials, and history host-owned, falling back
// cleanly when disabled, and failing closed (401/403 -> 501) when API Client edition is disabled.
func TestAPIClientMountedRealRC6WorkerAutomationStepAuthDisabledAndFallback(t *testing.T) {
	activeRoot := os.Getenv("OTTO_TEST_API_ACTIVE_ROOT")
	if activeRoot == "" {
		activeRoot = "/private/tmp/otto-api-rc6-focus-repack.abc5978d/generated/active"
	}
	if _, err := os.Stat(filepath.Join(activeRoot, "api", "active.json")); err != nil {
		t.Skip("pinned rc.6 active root absent:", err)
	}
	const (
		bearerSecret = "syn-auto-bearer-never-sent-to-worker"
		cookieSecret = "syn-auto-setcookie-never-sent-to-worker"
		envMarker    = "syn-auto-daemon-env-never-leaks"
	)
	t.Setenv("OTTO_TEST_DAEMON_SYNTHETIC_ENV", envMarker)

	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	var peerHits atomic.Int32
	var bearerMatches atomic.Int32
	var chainedHits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peerHits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+bearerSecret {
			bearerMatches.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Trace", "trace-ok")
		w.Header().Set("Set-Cookie", "sid="+cookieSecret)
		if r.URL.Path == "/v1/orders" {
			_, _ = w.Write([]byte(`{"order":{"id":"ord-42","total":99}}`))
			return
		}
		if r.URL.Path == "/v1/orders/ord-42" {
			chainedHits.Add(1)
			_, _ = w.Write([]byte(`{"detail":"ok","id":"ord-42"}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer peer.Close()

	lookupOn := func(k string) (string, bool) {
		if k == envAPIAutomationStepWorker {
			return "1", true
		}
		return "", false
	}
	lookupOff := func(k string) (string, bool) {
		if k == envAPIAutomationStepWorker {
			return "0", true
		}
		return "", false
	}
	realEval := resolveInstalledAPIAutomationStepEvaluator(activeRoot, lookupOn, 3*time.Second)
	if realEval == nil {
		t.Fatal("expected real rc.6 automation-step evaluator when OTTO_API_AUTOMATION_STEP_WORKER=1")
	}
	if offEval := resolveInstalledAPIAutomationStepEvaluator(activeRoot, lookupOff, 3*time.Second); offEval != nil {
		t.Fatal("expected nil automation-step evaluator when OTTO_API_AUTOMATION_STEP_WORKER=0")
	}

	var workerCalls, workerOK atomic.Int32
	observedEval := func(c context.Context, step map[string]any, outcome apiclient.StepOutcome) (*apiclient.StepEvaluationResult, error) {
		workerCalls.Add(1)
		res, err := realEval(c, step, outcome)
		if err == nil && res != nil {
			workerOK.Add(1)
		}
		return res, err
	}

	rOn, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{StepEvaluator: observedEval})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOn.Close() })
	hOn := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOn)

	rOff, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{StepEvaluator: nil})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rOff.Close() })
	hOff := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rOff)

	// Seed 2 saved requests (with host-owned encrypted bearer auth) + 2-step chained automation.
	req1Body, _ := json.Marshal(map[string]any{
		"name":      "Step 1 List",
		"method":    "GET",
		"url":       peer.URL + "/v1/orders",
		"body_mode": "none",
		"auth":      map[string]any{"type": "bearer", "token": bearerSecret},
	})
	w := f.call(hOn, "POST", f.path("requests"), string(req1Body))
	if w.Code != 200 {
		t.Fatalf("create req1 failed: code=%d", w.Code)
	}
	var req1 apiclient.Request
	if err := json.Unmarshal(w.Body.Bytes(), &req1); err != nil {
		t.Fatal(err)
	}
	req2Body, _ := json.Marshal(map[string]any{
		"name":      "Step 2 Detail",
		"method":    "GET",
		"url":       peer.URL + "/v1/orders/{{order_id}}",
		"body_mode": "none",
		"auth":      map[string]any{"type": "bearer", "token": bearerSecret},
	})
	w = f.call(hOn, "POST", f.path("requests"), string(req2Body))
	if w.Code != 200 {
		t.Fatalf("create req2 failed: code=%d", w.Code)
	}
	var req2 apiclient.Request
	if err := json.Unmarshal(w.Body.Bytes(), &req2); err != nil {
		t.Fatal(err)
	}

	autoBody, _ := json.Marshal(map[string]any{
		"name": "Chained Orders Check",
		"steps": []any{
			map[string]any{
				"request_id": req1.ID,
				"assertions": []any{
					map[string]any{"kind": "status", "op": "eq", "value": 200},
					map[string]any{"kind": "json_path", "op": "eq", "path": "order.id", "value": "ord-42"},
					map[string]any{"kind": "header", "op": "eq", "path": "X-Trace", "value": "trace-ok"},
				},
				"extract": []any{map[string]any{"var": "order_id", "path": "order.id"}},
			},
			map[string]any{
				"request_id": req2.ID,
				"assertions": []any{
					map[string]any{"kind": "status", "op": "eq", "value": 200},
					map[string]any{"kind": "json_path", "op": "eq", "path": "detail", "value": "ok"},
				},
			},
		},
	})
	w = f.call(hOn, "POST", f.path("automations"), string(autoBody))
	if w.Code != 200 {
		t.Fatalf("create automation failed: code=%d", w.Code)
	}
	var auto apiclient.Automation
	if err := json.Unmarshal(w.Body.Bytes(), &auto); err != nil {
		t.Fatal(err)
	}
	runPath := f.path("automations/" + auto.ID + "/run")

	// 1. Worker ENABLED invokes real rc.6 worker for both steps (workerOK == 2) with chained extraction & host-owned auth.
	gotOn := f.call(hOn, "POST", runPath, `{}`)
	var resOn apiclient.RunResult
	if gotOn.Code != 200 || json.Unmarshal(gotOn.Body.Bytes(), &resOn) != nil || !resOn.Passed || len(resOn.Steps) != 2 {
		t.Fatalf("worker-on automation run failed: code=%d passed=%v steps=%d", gotOn.Code, resOn.Passed, len(resOn.Steps))
	}
	if workerOK.Load() != 2 || peerHits.Load() != 2 || bearerMatches.Load() != 2 || chainedHits.Load() != 1 {
		t.Fatalf("worker-on causality mismatch: workerOK=%d peerHits=%d bearer=%d chained=%d", workerOK.Load(), peerHits.Load(), bearerMatches.Load(), chainedHits.Load())
	}
	for _, item := range []struct{ cat, val string }{
		{"bearer", bearerSecret},
		{"set_cookie", cookieSecret},
		{"daemon_env", envMarker},
	} {
		if bytes.Contains(gotOn.Body.Bytes(), []byte(item.val)) {
			t.Fatalf("worker-on automation response leaked category=%s", item.cat)
		}
	}

	// 2. Worker DISABLED fallback produces identical passing 2-step chained run natively on host.
	gotOff := f.call(hOff, "POST", runPath, `{}`)
	var resOff apiclient.RunResult
	if gotOff.Code != 200 || json.Unmarshal(gotOff.Body.Bytes(), &resOff) != nil || !resOff.Passed || len(resOff.Steps) != 2 {
		t.Fatalf("worker-off fallback automation run failed: code=%d passed=%v steps=%d", gotOff.Code, resOff.Passed, len(resOff.Steps))
	}
	if workerCalls.Load() != 2 || chainedHits.Load() != 2 {
		t.Fatalf("worker-off unexpectedly invoked worker or missed chain: workerCalls=%d chained=%d", workerCalls.Load(), chainedHits.Load())
	}

	// 3. Disabled API Client edition preserves auth/role checks (401/403) and fails closed (501) BEFORE HTTP send or worker exec.
	rDis, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		StepEvaluator: observedEval,
		Edition:       &apiClientEdition{Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rDis.Close() })
	hDis := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), rDis)

	unauthRec := httptest.NewRecorder()
	hDis.ServeHTTP(unauthRec, httptest.NewRequest("POST", runPath, strings.NewReader(`{}`)))
	if unauthRec.Code != 401 {
		t.Fatalf("disabled edition unauth expected 401, got %d", unauthRec.Code)
	}
	viewer, err := identity.New(f.store).Create(ctx, "auto-step-viewer", "not-used", "auto-step-viewer", false)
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
	vReq := httptest.NewRequest("POST", runPath, strings.NewReader(`{}`))
	vReq.Header.Set("Authorization", "Bearer "+viewerTok)
	vReq.Header.Set("Content-Type", "application/json")
	vRec := httptest.NewRecorder()
	hDis.ServeHTTP(vRec, vReq)
	if vRec.Code != 403 {
		t.Fatalf("disabled edition viewer run expected 403 before 501, got %d", vRec.Code)
	}
	ownerDis := f.call(hDis, "POST", runPath, `{}`)
	if ownerDis.Code != http.StatusNotImplemented || !strings.Contains(ownerDis.Body.String(), `"feature_disabled"`) {
		t.Fatalf("disabled edition owner run expected 501 feature_disabled, got code=%d", ownerDis.Code)
	}
	if peerHits.Load() != 4 || workerCalls.Load() != 2 {
		t.Fatalf("disabled edition executed upstream HTTP or worker: peerHits=%d workerCalls=%d", peerHits.Load(), workerCalls.Load())
	}
}
