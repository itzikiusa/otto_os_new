package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies mid-body timeout (headers arrive immediately, body stalls past timeout_ms)
// preserves "(request timeout N ms)" detail identically across both saved and ad-hoc
// execution routes so ResponseViewer.svelte's /timed? ?out/i hint stays accurate.
func TestIntegratedAPIClientMidBodyTimeoutPreservesDetailAcrossSavedAndAdHocProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-midbody-to-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "MidBody Timeout WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "partial-")
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer peer.Close()

	// 1. Ad-hoc execute mid-body timeout includes "(request timeout 45 ms)".
	adhocRaw, _ := json.Marshal(map[string]any{"method": "GET", "url": peer.URL + "/stall", "timeout_ms": 45})
	recAdhoc := call(t, f.app.handler, "POST", base+"execute", string(adhocRaw), token, nil)
	status(t, recAdhoc, 502)
	if !strings.Contains(recAdhoc.Body.String(), "request timeout 45 ms") {
		t.Fatalf("ad-hoc mid-body timeout lost timeout detail: %s", recAdhoc.Body.String())
	}

	// 2. Saved execute mid-body timeout ALSO includes "(request timeout 45 ms)".
	saveRaw, _ := json.Marshal(map[string]any{
		"name":   "Stall MidBody",
		"method": "GET",
		"url":    peer.URL + "/stall",
		"extras": map[string]any{"settings": map[string]any{"timeout_ms": 45}},
	})
	recSave := call(t, f.app.handler, "POST", base+"requests", string(saveRaw), token, nil)
	status(t, recSave, 200)
	var saved apiclient.Request
	if err = json.Unmarshal(recSave.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	recSaved := call(t, f.app.handler, "POST", base+"requests/"+saved.ID+"/execute", `{}`, token, nil)
	status(t, recSaved, 502)
	if !strings.Contains(recSaved.Body.String(), "request timeout 45 ms") {
		t.Fatalf("saved mid-body timeout lost timeout detail: %s", recSaved.Body.String())
	}
}
