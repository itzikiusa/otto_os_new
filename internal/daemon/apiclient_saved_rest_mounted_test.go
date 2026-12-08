package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/apiclient"
)

// TestAPIClientMountedSavedRESTExecutionTimeoutCancellationReplayAndSecretRedaction
// closes ordinary saved REST execution, timeout cancellation, and replay while
// preserving encrypted credential references and redacted history.
func TestAPIClientMountedSavedRESTExecutionTimeoutCancellationReplayAndSecretRedaction(t *testing.T) {
	ctx := context.Background()
	f := newAPIClientHostFixture(t)
	f.allowLocal(t)

	const (
		bearerSecret = "syn-rest-bearer-never-leaks"
		apiKeySecret = "syn-rest-apikey-never-leaks"
	)
	var hits atomic.Int32
	var authMatches atomic.Int32
	var apiKeyMatches atomic.Int32
	var blockNext atomic.Bool
	var canceledUpstream atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") == "Bearer "+bearerSecret {
			authMatches.Add(1)
		}
		if r.Header.Get("X-Api-Key") == apiKeySecret {
			apiKeyMatches.Add(1)
		}
		if blockNext.Load() {
			select {
			case <-r.Context().Done():
				canceledUpstream.Store(true)
			case <-time.After(3 * time.Second):
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `"}`))
	}))
	defer upstream.Close()

	r, err := composeAPIClient(ctx, f.store, f.tokens, f.policy, f.bus, f.secret, f.guard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := dispatchAPIClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(418) }), r)

	headers := []any{
		map[string]any{"key": "X-Trace", "value": "trace-ok", "enabled": true},
		map[string]any{"key": "X-Api-Key", "value": apiKeySecret, "enabled": true},
	}
	createPayload, _ := json.Marshal(map[string]any{
		"name":      "Orders REST",
		"method":    "GET",
		"url":       upstream.URL + "/v1/orders",
		"headers":   headers,
		"body_mode": "none",
		"auth":      map[string]any{"type": "bearer", "token": bearerSecret},
	})
	w := f.call(h, "POST", f.path("requests"), string(createPayload))
	if w.Code != 200 {
		t.Fatalf("create saved request failed: code=%d", w.Code)
	}
	if bytes.Contains(w.Body.Bytes(), []byte(bearerSecret)) {
		t.Fatal("saved request response leaked category=auth_bearer")
	}
	var saved apiclient.Request
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	execPath := f.path("requests/" + saved.ID + "/execute")
	run1 := f.call(h, "POST", execPath, `{}`)
	if run1.Code != 200 || hits.Load() != 1 || authMatches.Load() != 1 || apiKeyMatches.Load() != 1 {
		t.Fatalf("saved execute 1 failed: code=%d hits=%d auth=%d apikey=%d", run1.Code, hits.Load(), authMatches.Load(), apiKeyMatches.Load())
	}
	if bytes.Contains(run1.Body.Bytes(), []byte(bearerSecret)) || bytes.Contains(run1.Body.Bytes(), []byte(apiKeySecret)) {
		t.Fatal("execute 1 response leaked credential category")
	}

	// Timeout cancellation cancels upstream cleanly with zero duplicate sends.
	blockNext.Store(true)
	runTimeout := f.call(h, "POST", execPath, `{"timeout_ms":100}`)
	if runTimeout.Code == 200 || bytes.Contains(runTimeout.Body.Bytes(), []byte(bearerSecret)) || bytes.Contains(runTimeout.Body.Bytes(), []byte(apiKeySecret)) {
		t.Fatalf("expected timeout failure without leak: code=%d", runTimeout.Code)
	}
	deadline := time.Now().Add(time.Second)
	for !canceledUpstream.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hits.Load() != 2 || !canceledUpstream.Load() {
		t.Fatalf("expected single canceled upstream send: hits=%d canceled=%v", hits.Load(), canceledUpstream.Load())
	}

	// Rename omitting auth preserves encrypted $secret ref on replay.
	blockNext.Store(false)
	updPayload, _ := json.Marshal(map[string]any{
		"name":    "Orders REST Renamed",
		"method":  "GET",
		"url":     upstream.URL + "/v1/orders",
		"headers": headers,
	})
	if upd := f.call(h, "PATCH", f.path("requests/"+saved.ID), string(updPayload)); upd.Code != 200 {
		t.Fatalf("rename saved request failed: code=%d", upd.Code)
	}
	runReplay := f.call(h, "POST", execPath, `{}`)
	if runReplay.Code != 200 || hits.Load() != 3 || authMatches.Load() != 3 || apiKeyMatches.Load() != 3 {
		t.Fatalf("replay failed or lost credential ref: code=%d hits=%d auth=%d apikey=%d", runReplay.Code, hits.Load(), authMatches.Load(), apiKeyMatches.Load())
	}
	histFinal := f.call(h, "GET", f.path("history"), "")
	if histFinal.Code != 200 || bytes.Contains(histFinal.Body.Bytes(), []byte(bearerSecret)) || bytes.Contains(histFinal.Body.Bytes(), []byte(apiKeySecret)) {
		t.Fatalf("final history invalid or leaked secret: code=%d", histFinal.Code)
	}
}
