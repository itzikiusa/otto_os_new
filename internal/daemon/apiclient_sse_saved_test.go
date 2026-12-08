package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies saved SSE request transport refusal on HTTP-only execute and mounted
// /ws/api-client/stream delivery with stored $secret api_key + cross-host redirect stop.
func TestIntegratedAPIClientSavedSSEAuthAndCredentialRedirectProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-sse-saved-owner", true)
	wsRow, err := workspaces.New(f.store).Create(context.Background(), "Saved SSE fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, wsRow.ID); err != nil {
		t.Fatal(err)
	}
	const streamKey = "synthetic-sse-apikey-94"
	var foreignHits atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: leaked\n\n"))
	}))
	defer foreign.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Stream-Key") != streamKey {
			t.Errorf("missing resolved X-Stream-Key header")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, foreign.URL+"/leak", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: hello-saved-sse\n\n"))
	}))
	defer upstream.Close()

	base := "/api/v1/workspaces/" + wsRow.ID + "/api-client/"
	saveRaw, _ := json.Marshal(map[string]any{
		"name":   "Saved SSE",
		"method": "GET",
		"url":    upstream.URL + "/events",
		"auth":   map[string]any{"type": "api_key", "in": "header", "key": "X-Stream-Key", "value": streamKey},
		"extras": map[string]any{"transport": "sse"},
	})
	recSave := call(t, f.app.handler, "POST", base+"requests", string(saveRaw), token, nil)
	status(t, recSave, 200)
	var saved apiclient.Request
	if err = json.Unmarshal(recSave.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	// 1. Saved execute refuses non-HTTP transport cleanly.
	status(t, call(t, f.app.handler, "POST", base+"requests/"+saved.ID+"/execute", `{}`, token, nil), 400)

	// 2. Mounted /ws/api-client/stream streams SSE with resolved $secret api_key.
	srv := httptest.NewServer(f.app.handler)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/api-client/stream?workspace_id=" + wsRow.ID
	dial := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}

	conn, _, err := dial.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err = conn.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": saved.URL, "auth": saved.Auth}}); err != nil {
		t.Fatal(err)
	}
	gotData := false
	for i := 0; i < 4; i++ {
		_, raw, e := conn.ReadMessage()
		if e != nil {
			break
		}
		var frame map[string]any
		if json.Unmarshal(raw, &frame) == nil && frame["data"] == "hello-saved-sse" {
			gotData = true
			break
		}
	}
	if !gotData {
		t.Fatalf("saved SSE event not delivered over /ws/api-client/stream")
	}

	// 3. Cross-host SSE redirect carrying api_key header stops before reaching foreign peer.
	conn2, _, err := dial.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()
	conn2.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err = conn2.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": upstream.URL + "/redirect", "auth": saved.Auth}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_, _, e := conn2.ReadMessage()
		if e != nil {
			break
		}
	}
	if foreignHits.Load() != 0 {
		t.Fatalf("credentialed SSE followed cross-host redirect: hits=%d", foreignHits.Load())
	}
}
