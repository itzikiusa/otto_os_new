package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies POST /workspaces/{wid}/api-client/execute honors debug_session_id wire parity
// (matching Rust crates/otto-core/src/api/api_client.rs:126 and ui/src/lib/api/types/api-client.ts:322)
// by failing closed with HTTP 400 "no live debug session" instead of silently ignoring
// debug_session_id via IgnoredAny and reaching upstream.
func TestIntegratedAPIClientExecuteDebugSessionIDParityFailClosedProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-94-debug-parity-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Debug Parity WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer peer.Close()

	// Authentication and the debug-session guard both precede any upstream request.
	request := map[string]any{
		"method": "GET", "url": peer.URL + "/orders", "follow_redirects": true,
		"debug_session_id": "dbg_none",
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "POST", base+"execute", string(body), "", nil), http.StatusUnauthorized)
	for _, id := range []string{"dbg_none", "", "   "} {
		request["debug_session_id"] = id
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		rec := call(t, f.app.handler, "POST", base+"execute", string(body), token, nil)
		status(t, rec, http.StatusBadRequest)
		if !strings.Contains(rec.Body.String(), "no live debug session") {
			t.Fatalf("expected no live debug session for %q, got: %s", id, rec.Body.String())
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid debug session sent %d upstream requests", hits.Load())
	}

	request["debug_session_id"] = nil
	body, err = json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "POST", base+"execute", string(body), token, nil), http.StatusOK)
	delete(request, "debug_session_id")
	body, err = json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "POST", base+"execute", string(body), token, nil), http.StatusOK)
	if hits.Load() != 2 {
		t.Fatalf("expected a normal send for both null and omitted debug ID, got %d", hits.Load())
	}
}
