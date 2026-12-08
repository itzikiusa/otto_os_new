package daemon

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Normal end-to-end proof for the first stable Go/Wails saved-request endpoint:
// POST /api/v1/workspaces/{wid}/api-client/requests/{id}/execute
// Exercises persisted saved GET, HEAD, and POST through the single mounted
// apiClientRuntime / apiclient.Executor / netguard.Guard path with synthetic
// loopback peers only (no remote calls, no duplicate transport).
func TestIntegratedAPIClientSavedGETHEADPOSTNormalProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, ownerToken := seedAccount(t, f, "api-saved-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Saved API Go/Wails fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	// Viewer with api_client:edit grant still cannot execute saved requests (Editor role required).
	viewer, viewerToken := seedAccount(t, f, "api-saved-viewer", false)
	if err = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(f.store).SetMember(context.Background(), ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	// Second editor proves per-(workspace, user) cookie-jar isolation.
	peerEditor, peerEditorToken := seedAccount(t, f, "api-saved-editor2", false)
	if err = f.app.grants.SetGrants(context.Background(), peerEditor.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	if err = workspaces.New(f.store).SetMember(context.Background(), ws.ID, peerEditor.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}

	const secretVal = "synthetic-wails-saved-secret-77"
	var hits atomic.Int32
	gzipBytes := func(text string) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = io.WriteString(gz, text)
		_ = gz.Close()
		return buf.Bytes()
	}

	// Synthetic plain HTTP loopback peer for HEAD -> GET -> POST flow.
	httpPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Fixture-Key") != secretVal {
			t.Errorf("%s %s missing resolved secret header", r.Method, r.URL.Path)
		}
		switch r.Method {
		case http.MethodHead:
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "saved-flow", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Content-Length", "42")
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			payload := gzipBytes(`{"method":"GET","cookie":"` + r.Header.Get("Cookie") + `","echo":"` + secretVal + `"}`)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case http.MethodPost:
			body, _ := io.ReadAll(r.Body)
			payload := gzipBytes(`{"method":"POST","cookie":"` + r.Header.Get("Cookie") + `","req":"` + string(body) + `","pad":"` + strings.Repeat("p", 70*1024) + `"}`)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(payload)
		}
	}))
	defer httpPeer.Close()

	// Synthetic self-signed TLS loopback peer to prove inherited TLS trust vs explicit tls_verify=false.
	tlsPeer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"tls":"ok"}`)
	}))
	tlsPeer.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsPeer.StartTLS()
	defer tlsPeer.Close()

	save := func(payload map[string]any) apiclient.Request {
		raw, _ := json.Marshal(payload)
		rec := call(t, f.app.handler, "POST", base+"requests", string(raw), ownerToken, nil)
		status(t, rec, 200)
		if strings.Contains(rec.Body.String(), secretVal) {
			t.Fatalf("saved request leaked secret: %s", rec.Body.String())
		}
		var req apiclient.Request
		if err := json.Unmarshal(rec.Body.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		return req
	}

	authCfg := map[string]any{"type": "api_key", "in": "header", "key": "X-Fixture-Key", "value": secretVal}
	headReq := save(map[string]any{"name": "Saved HEAD", "method": "HEAD", "url": httpPeer.URL + "/head", "auth": authCfg})
	getReq := save(map[string]any{"name": "Saved GET", "method": "GET", "url": httpPeer.URL + "/get", "auth": authCfg})
	postReq := save(map[string]any{"name": "Saved POST", "method": "POST", "url": httpPeer.URL + "/post", "body_mode": "raw", "body": "hello-post", "auth": authCfg})
	tlsDefaultReq := save(map[string]any{"name": "TLS default", "method": "GET", "url": tlsPeer.URL + "/tls"})
	tlsOptOutReq := save(map[string]any{"name": "TLS opt-out", "method": "GET", "url": tlsPeer.URL + "/tls", "extras": map[string]any{"settings": map[string]any{"tls_verify": false}}})

	// 1. Authorization & confirmation gates must reject before any upstream send.
	status(t, call(t, f.app.handler, "POST", base+"requests/"+getReq.ID+"/execute", `{}`, "", nil), 401)
	status(t, call(t, f.app.handler, "POST", base+"requests/"+getReq.ID+"/execute", `{}`, viewerToken, nil), 403)
	recNoConfirm := call(t, f.app.handler, "POST", base+"requests/"+postReq.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recNoConfirm, 409)
	if !strings.Contains(recNoConfirm.Body.String(), "needs_confirm=method") {
		t.Fatalf("expected method confirm conflict, got %s", recNoConfirm.Body.String())
	}
	if hits.Load() != 0 {
		t.Fatalf("denied/unconfirmed calls reached peer: %d", hits.Load())
	}

	// 2. Saved HEAD (safe, no confirm) strips gzip headers and stores Set-Cookie in owner's jar.
	recHead := call(t, f.app.handler, "POST", base+"requests/"+headReq.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recHead, 200)
	var headOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recHead.Body.Bytes(), &headOut); err != nil {
		t.Fatal(err)
	}
	if headOut.Response.Status != 200 || headOut.Response.Body != "" || headOut.HistoryID == "" {
		t.Fatalf("unexpected HEAD response: %+v", headOut)
	}
	for _, row := range headOut.Response.Headers.([]any) {
		m := row.(map[string]any)
		k := strings.ToLower(m["key"].(string))
		if k == "content-encoding" || k == "content-length" {
			t.Fatalf("HEAD did not strip %s header", k)
		}
		if k == "set-cookie" && m["value"] != apiclient.SecretMask {
			t.Fatalf("HEAD Set-Cookie was not masked: %v", m["value"])
		}
	}

	// 3. Saved GET (safe, no confirm) decodes gzip, echoes owner's cookie, and scrubs secret.
	recGet := call(t, f.app.handler, "POST", base+"requests/"+getReq.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recGet, 200)
	if strings.Contains(recGet.Body.String(), secretVal) {
		t.Fatalf("GET response leaked secret: %s", recGet.Body.String())
	}
	var getOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recGet.Body.Bytes(), &getOut); err != nil {
		t.Fatal(err)
	}
	if getOut.Response.Status != 200 || !strings.Contains(getOut.Response.Body, `"cookie":"sid=saved-flow"`) || !strings.Contains(getOut.Response.Body, apiclient.SecretMask) {
		t.Fatalf("unexpected GET decoded body: %s", getOut.Response.Body)
	}

	// Second editor must NOT inherit owner's cookie jar.
	recPeerGet := call(t, f.app.handler, "POST", base+"requests/"+getReq.ID+"/execute", `{}`, peerEditorToken, nil)
	status(t, recPeerGet, 200)
	var peerGetOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recPeerGet.Body.Bytes(), &peerGetOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(peerGetOut.Response.Body, `"cookie":""`) {
		t.Fatalf("cookie leaked across users: %s", peerGetOut.Response.Body)
	}

	// 4. Saved POST (with confirm:true) decodes gzip, sends body + cookie, and truncates history at 64 KiB.
	recPost := call(t, f.app.handler, "POST", base+"requests/"+postReq.ID+"/execute", `{"confirm":true}`, ownerToken, nil)
	status(t, recPost, 200)
	var postOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recPost.Body.Bytes(), &postOut); err != nil {
		t.Fatal(err)
	}
	if postOut.Response.Status != 201 || !strings.Contains(postOut.Response.Body, `"req":"hello-post"`) || !strings.Contains(postOut.Response.Body, `"cookie":"sid=saved-flow"`) {
		t.Fatalf("unexpected POST decoded body (len=%d)", len(postOut.Response.Body))
	}
	recHist := call(t, f.app.handler, "GET", base+"history/"+postOut.HistoryID, "", ownerToken, nil)
	status(t, recHist, 200)
	if strings.Contains(recHist.Body.String(), secretVal) {
		t.Fatalf("history disclosed secret")
	}
	var histEntry map[string]any
	if err = json.Unmarshal(recHist.Body.Bytes(), &histEntry); err != nil {
		t.Fatal(err)
	}
	histResp := histEntry["response"].(map[string]any)
	if len(histResp["body"].(string)) > 64*1024 || histResp["truncated"] != true {
		t.Fatalf("history body not capped at 64 KiB: len=%d truncated=%v", len(histResp["body"].(string)), histResp["truncated"])
	}

	// 5. Existing TLS trust: default rejects self-signed peer; explicit tls_verify=false succeeds.
	status(t, call(t, f.app.handler, "POST", base+"requests/"+tlsDefaultReq.ID+"/execute", `{}`, ownerToken, nil), 502)
	recTLS := call(t, f.app.handler, "POST", base+"requests/"+tlsOptOutReq.ID+"/execute", `{}`, ownerToken, nil)
	status(t, recTLS, 200)
	var tlsOut apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recTLS.Body.Bytes(), &tlsOut); err != nil {
		t.Fatal(err)
	}
	if tlsOut.Response.Status != 200 || tlsOut.Response.Body != `{"tls":"ok"}` {
		t.Fatalf("explicit tls_verify=false failed: status=%d body=%q", tlsOut.Response.Status, tlsOut.Response.Body)
	}
}
