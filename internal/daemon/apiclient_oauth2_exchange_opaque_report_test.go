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

// Verifies mounted POST .../oauth2/token exchange using a saved opaque $secret
// reference and confirms request/summary/overview/history readbacks carry opaque
// references or masks only (never raw client_secret or access_token bytes).
func TestIntegratedAPIClientOAuth2TokenExchangeAndReadbackOpaqueNamesOnlyProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-oauth-exch-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "OAuth Exchange Opaque WS", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"

	const clientSecret = "oauth2-client-secret-46"
	const issuedAccess = "oauth2-issued-access-46"
	const issuedRefresh = "oauth2-issued-refresh-46"

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "cid-46" || r.Form.Get("client_secret") != clientSecret {
				http.Error(w, "bad client credentials", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"`+issuedAccess+`","refresh_token":"`+issuedRefresh+`","token_type":"Bearer","expires_in":3600}`)
		case "/resource":
			if r.Header.Get("Authorization") != "Bearer "+issuedAccess {
				http.Error(w, "missing exchanged token", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"resource":"ok-46"}`)
		}
	}))
	defer peer.Close()

	// 1. Save OAuth2 request with client_secret stored in Keychain.
	savePayload, _ := json.Marshal(map[string]any{
		"name":   "OAuth Exchange Req",
		"method": "GET",
		"url":    peer.URL + "/resource",
		"auth": map[string]any{
			"type":          "oauth2",
			"grant":         "client_credentials",
			"token_url":     peer.URL + "/token",
			"client_id":     "cid-46",
			"client_secret": clientSecret,
		},
	})
	recSave := call(t, f.app.handler, "POST", base+"requests", string(savePayload), token, nil)
	status(t, recSave, 200)
	if strings.Contains(recSave.Body.String(), clientSecret) {
		t.Fatalf("save response leaked client_secret: %s", recSave.Body.String())
	}
	var saved apiclient.Request
	if err = json.Unmarshal(recSave.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	authMap, _ := saved.Auth.(map[string]any)
	ref, ok := apiclient.MarkerRef(authMap["client_secret"])
	if !ok || ref != apiclient.RequestSecretRef(saved.ID) {
		t.Fatalf("expected opaque client_secret ref, got %+v", authMap)
	}

	// 2. Call mounted POST .../oauth2/token using the opaque client_secret reference.
	tokenPayload, _ := json.Marshal(map[string]any{
		"grant":         "client_credentials",
		"token_url":     peer.URL + "/token",
		"client_id":     "cid-46",
		"client_secret": authMap["client_secret"],
	})
	recTok := call(t, f.app.handler, "POST", base+"oauth2/token", string(tokenPayload), token, nil)
	status(t, recTok, 200)
	var tokResp map[string]any
	if err = json.Unmarshal(recTok.Body.Bytes(), &tokResp); err != nil || tokResp["access_token"] != issuedAccess {
		t.Fatalf("oauth2/token exchange failed: body=%s err=%v", recTok.Body.String(), err)
	}

	// 3. Persist obtained token into saved request and execute.
	patchPayload, _ := json.Marshal(map[string]any{
		"name":   saved.Name,
		"method": saved.Method,
		"url":    saved.URL,
		"auth": map[string]any{
			"type":          "oauth2",
			"grant":         "client_credentials",
			"token_url":     peer.URL + "/token",
			"client_id":     "cid-46",
			"client_secret": authMap["client_secret"],
			"access_token":  issuedAccess,
			"refresh_token": issuedRefresh,
			"token_type":    "Bearer",
		},
	})
	recPatch := call(t, f.app.handler, "PATCH", base+"requests/"+saved.ID, string(patchPayload), token, nil)
	status(t, recPatch, 200)

	recRun := call(t, f.app.handler, "POST", base+"requests/"+saved.ID+"/execute", `{}`, token, nil)
	status(t, recRun, 200)
	var runResp apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recRun.Body.Bytes(), &runResp); err != nil || runResp.Response.Body != `{"resource":"ok-46"}` {
		t.Fatalf("saved OAuth2 execute failed: %+v err=%v", runResp, err)
	}

	// 4. Verify all readbacks (request, summaries, overview, history) expose ONLY opaque names/masks.
	for _, endpoint := range []string{
		base + "requests/" + saved.ID,
		base + "requests/summaries",
		base + "overview",
		base + "history/" + runResp.HistoryID,
	} {
		rec := call(t, f.app.handler, "GET", endpoint, "", token, nil)
		status(t, rec, 200)
		body := rec.Body.String()
		for _, secret := range []string{clientSecret, issuedAccess, issuedRefresh} {
			if strings.Contains(body, secret) {
				t.Fatalf("endpoint %s leaked raw secret bytes: %s", endpoint, body)
			}
		}
	}
}
