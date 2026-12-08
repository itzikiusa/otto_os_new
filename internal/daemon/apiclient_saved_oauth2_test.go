package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Proves an ordinary saved OAuth2 request exchanges via stored $secret client_secret
// reference and executes via POST .../requests/{id}/execute using the stored access_token.
func TestIntegratedAPIClientSavedOAuth2StoredCredentialReferenceProof(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-saved-oauth2-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Saved OAuth2 fixture", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); err != nil {
		t.Fatal(err)
	}
	const clientSecret = "mock-fixture-clientsecret-not-a-credential"
	const accessToken = "mock-fixture-accesstoken-not-a-credential"
	var tokenHits, resourceHits atomic.Int32

	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			tokenHits.Add(1)
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "svc-client" || r.Form.Get("client_secret") != clientSecret {
				t.Errorf("unexpected oauth2 token form: %v", r.Form)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"`+accessToken+`","token_type":"Bearer","expires_in":3600}`)
		case "/protected":
			resourceHits.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+accessToken {
				t.Errorf("missing oauth2 bearer token: %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"oauth2":"ok","echo":"`+accessToken+`"}`)
		}
	}))
	defer peer.Close()

	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"
	saveRaw, _ := json.Marshal(map[string]any{
		"name":   "Saved OAuth2 Client",
		"method": "GET",
		"url":    peer.URL + "/protected",
		"auth": map[string]any{
			"type":          "oauth2",
			"grant":         "client_credentials",
			"token_url":     peer.URL + "/oauth/token",
			"client_id":     "svc-client",
			"client_secret": clientSecret,
			"scope":         "read",
		},
	})
	recSave := call(t, f.app.handler, "POST", base+"requests", string(saveRaw), token, nil)
	status(t, recSave, 200)
	if strings.Contains(recSave.Body.String(), clientSecret) {
		t.Fatalf("client_secret leaked on save")
	}
	var saved apiclient.Request
	if err = json.Unmarshal(recSave.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}

	// 1. Exchange token via stored $secret reference (never re-sending raw client_secret).
	tokReqRaw, _ := json.Marshal(map[string]any{
		"grant":         "client_credentials",
		"token_url":     peer.URL + "/oauth/token",
		"client_id":     "svc-client",
		"client_secret": map[string]any{"$secret": apiclient.RequestSecretRef(saved.ID)},
		"scope":         "read",
	})
	recTok := call(t, f.app.handler, "POST", base+"oauth2/token", string(tokReqRaw), token, nil)
	status(t, recTok, 200)
	var tokOut map[string]any
	if err = json.Unmarshal(recTok.Body.Bytes(), &tokOut); err != nil || tokOut["access_token"] != accessToken {
		t.Fatalf("unexpected oauth2/token output: err=%v body=%s", err, recTok.Body.String())
	}

	// 2. Persist returned access_token onto saved request while preserving $secret client_secret.
	updateRaw, _ := json.Marshal(map[string]any{
		"name":   saved.Name,
		"method": saved.Method,
		"url":    saved.URL,
		"auth": map[string]any{
			"type":          "oauth2",
			"grant":         "client_credentials",
			"token_url":     peer.URL + "/oauth/token",
			"client_id":     "svc-client",
			"client_secret": map[string]any{"$secret": apiclient.RequestSecretRef(saved.ID)},
			"access_token":  accessToken,
			"token_type":    "Bearer",
		},
	})
	recUpd := call(t, f.app.handler, "PATCH", base+"requests/"+saved.ID, string(updateRaw), token, nil)
	status(t, recUpd, 200)
	var authJSON string
	if err = f.store.Reader.QueryRow(`SELECT auth_json FROM api_requests WHERE id=?`, saved.ID).Scan(&authJSON); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(authJSON, clientSecret) || strings.Contains(authJSON, accessToken) {
		t.Fatalf("oauth2 secret persisted in plaintext SQLite auth_json")
	}

	// 3. Execute saved request via POST .../requests/{id}/execute using stored credential reference.
	recExec := call(t, f.app.handler, "POST", base+"requests/"+saved.ID+"/execute", `{}`, token, nil)
	status(t, recExec, 200)
	if strings.Contains(recExec.Body.String(), accessToken) || strings.Contains(recExec.Body.String(), clientSecret) {
		t.Fatalf("oauth2 secret leaked in saved execute response")
	}
	var out apiclient.RunSavedRequestResp
	if err = json.Unmarshal(recExec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Response.Status != 200 || !strings.Contains(out.Response.Body, `"oauth2":"ok"`) || !strings.Contains(out.Response.Body, apiclient.SecretMask) || tokenHits.Load() != 1 || resourceHits.Load() != 1 {
		t.Fatalf("unexpected saved oauth2 execute result: out=%+v tokenHits=%d resourceHits=%d", out, tokenHits.Load(), resourceHits.Load())
	}
}
