package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Verifies persisted REST request defaults and explicit timeout_ms, follow_redirects,
// and tls_verify settings on the mounted Go executor (POST .../requests/{id}/execute).
func TestIntegratedAPIClientSavedSettingsDefaultsTimeoutRedirectTLSProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-settings-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Saved Settings fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	httpPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redir":
			http.Redirect(w, r, "/done", http.StatusFound)
		case "/done":
			_, _ = io.WriteString(w, "followed")
		case "/slow":
			select {
			case <-time.After(80 * time.Millisecond):
				_, _ = io.WriteString(w, "slow-ok")
			case <-r.Context().Done():
			}
		}
	}))
	defer httpPeer.Close()

	tlsPeer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "tls-ok")
	}))
	tlsPeer.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsPeer.StartTLS()
	defer tlsPeer.Close()

	save := func(payload map[string]any) apiclient.Request {
		raw, _ := json.Marshal(payload)
		rec := call(t, f.app.handler, "POST", base+"requests", string(raw), token, nil)
		status(t, rec, 200)
		var req apiclient.Request
		if err := json.Unmarshal(rec.Body.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}

	defaultRedir := save(map[string]any{"name": "Default Redir", "method": "GET", "url": httpPeer.URL + "/redir"})
	noRedir := save(map[string]any{"name": "No Redir", "method": "GET", "url": httpPeer.URL + "/redir", "extras": map[string]any{"settings": map[string]any{"follow_redirects": false}}})
	shortTimeout := save(map[string]any{"name": "Short Timeout", "method": "GET", "url": httpPeer.URL + "/slow", "extras": map[string]any{"settings": map[string]any{"timeout_ms": 20}}})
	defaultTLS := save(map[string]any{"name": "Default TLS", "method": "GET", "url": tlsPeer.URL + "/tls"})
	optOutTLS := save(map[string]any{"name": "OptOut TLS", "method": "GET", "url": tlsPeer.URL + "/tls", "extras": map[string]any{"settings": map[string]any{"tls_verify": false}}})

	// 1. Default follows redirects (302 -> 200).
	rec := call(t, f.app.handler, "POST", base+"requests/"+defaultRedir.ID+"/execute", `{}`, token, nil)
	status(t, rec, 200)
	var out apiclient.RunSavedRequestResp
	if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Response.Status != 200 || out.Response.Body != "followed" {
		t.Fatalf("default redirect failed: out=%+v err=%v", out, err)
	}

	// 2. Explicit follow_redirects=false returns 302.
	rec = call(t, f.app.handler, "POST", base+"requests/"+noRedir.ID+"/execute", `{}`, token, nil)
	status(t, rec, 200)
	if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Response.Status != 302 {
		t.Fatalf("follow_redirects=false failed: out=%+v err=%v", out, err)
	}

	// 3. Explicit saved timeout_ms=20 times out (502); per-run timeout_ms=1500 overrides to succeed (200).
	status(t, call(t, f.app.handler, "POST", base+"requests/"+shortTimeout.ID+"/execute", `{}`, token, nil), 502)
	rec = call(t, f.app.handler, "POST", base+"requests/"+shortTimeout.ID+"/execute", `{"timeout_ms":1500}`, token, nil)
	status(t, rec, 200)
	if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Response.Status != 200 || out.Response.Body != "slow-ok" {
		t.Fatalf("timeout_ms override failed: out=%+v err=%v", out, err)
	}

	// 4. Default TLS rejects self-signed cert (502); explicit tls_verify=false succeeds (200).
	status(t, call(t, f.app.handler, "POST", base+"requests/"+defaultTLS.ID+"/execute", `{}`, token, nil), 502)
	rec = call(t, f.app.handler, "POST", base+"requests/"+optOutTLS.ID+"/execute", `{}`, token, nil)
	status(t, rec, 200)
	if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Response.Status != 200 || out.Response.Body != "tls-ok" {
		t.Fatalf("tls_verify=false failed: out=%+v err=%v", out, err)
	}
}
