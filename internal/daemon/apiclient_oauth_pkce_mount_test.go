package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/apiclient"
	"otto/internal/apiclient/oauth"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"testing"
)

// Exercises the actual mounted application boundary end to end. The provider,
// resource endpoint, state and secret store are private owned fixtures only.
func TestIntegratedAPIClientOAuthActualPublicPKCEAndSharedRESTCredentials(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "oauth-mounted-owner", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "OAuth mounted private", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); e != nil {
		t.Fatal(e)
	}
	var tokenHits, resourceHits atomic.Int32
	challenge := new(atomic.Value)
	challenge.Store("")
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenHits.Add(1)
			if e := r.ParseForm(); e != nil {
				t.Error(e)
			}
			verifier := r.Form.Get("code_verifier")
			if len(verifier) != 43 || oauth.Challenge(verifier) != challenge.Load().(string) || r.Form.Get("code") != "private-mounted-code" || r.Form.Get("client_secret") != "private-mounted-client" || r.Form.Get("redirect_uri") != f.options.apiOrigin+"/api/v1/api-client/oauth2/callback" {
				t.Error("mounted source PKCE form mismatch")
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"access_token":"private-mounted-access","refresh_token":"private-mounted-refresh","token_type":"Bearer"}`)
			return
		}
		resourceHits.Add(1)
		if r.URL.Path != "/resource" || r.Header.Get("Authorization") != "Bearer private-mounted-access" {
			t.Error("mounted REST executor did not resolve browser token")
		}
		io.WriteString(w, "private mounted resource")
	}))
	defer peer.Close()
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"
	raw, _ := json.Marshal(apiclient.UpsertRequest{Name: "Mounted OAuth", Method: "GET", URL: peer.URL + "/resource", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "authorization_url": "https://auth.example/authorize?keep=one&keep=two", "token_url": peer.URL + "/token", "client_id": "client", "client_secret": "private-mounted-client", "scope": "read write"}})
	w := call(t, f.app.handler, "POST", base+"requests", string(raw), token, nil)
	status(t, w, 200)
	var saved apiclient.Request
	if e = json.Unmarshal(w.Body.Bytes(), &saved); e != nil || saved.ID == "" {
		t.Fatal("actual saved request missing", e)
	}
	startBody, _ := json.Marshal(map[string]string{"request_id": saved.ID})
	w = call(t, f.app.handler, "POST", base+"oauth2/authorize", string(startBody), token, func(r *http.Request) {
		r.Host = "attacker.example"
		r.Header.Set("X-Forwarded-Host", "attacker.example")
	})
	// The actual outer Host guard rejects an unknown Host before OAuth. The
	// trusted-origin check then runs with the valid local Host and forged hints.
	status(t, w, 421)
	w = call(t, f.app.handler, "POST", base+"oauth2/authorize", string(startBody), token, func(r *http.Request) {
		r.Header.Set("X-Forwarded-Host", "attacker.example")
		r.Header.Set("Forwarded", "host=attacker.example;proto=https")
	})
	status(t, w, 200)
	var start oauth.StartResponse
	if e = json.Unmarshal(w.Body.Bytes(), &start); e != nil {
		t.Fatal(e)
	}
	if start.RedirectURI != f.options.apiOrigin+"/api/v1/api-client/oauth2/callback" {
		t.Fatal("request host replaced captured listener origin")
	}
	authorization, e := url.Parse(start.AuthorizationURL)
	if e != nil {
		t.Fatal(e)
	}
	query := authorization.Query()
	challenge.Store(query.Get("code_challenge"))
	if query.Get("state") != start.FlowID || query.Get("code_challenge_method") != "S256" || query.Get("redirect_uri") != start.RedirectURI || len(query["keep"]) != 2 {
		t.Fatal("mounted authorize URL lost source PKCE/query contract")
	}
	callback := "/api/v1/api-client/oauth2/callback?state=" + url.QueryEscape(start.FlowID) + "&code=private-mounted-code"
	w = call(t, f.app.handler, "GET", callback, "", "invalid-private-bearer", nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "Authorization complete") {
		t.Fatal("public mounted callback did not finish actual exchange")
	}
	w = call(t, f.app.handler, "GET", base+"oauth2/flows/"+start.FlowID, "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"status":"completed"`) || strings.Contains(w.Body.String(), "private-mounted-access") {
		t.Fatal("source status/privacy mismatch")
	}
	w = call(t, f.app.handler, "GET", base+"requests/"+saved.ID, "", token, nil)
	status(t, w, 200)
	if e = json.Unmarshal(w.Body.Bytes(), &saved); e != nil {
		t.Fatal(e)
	}
	rawBlob, ok, e := vault.Get(apiclient.RequestSecretRef(saved.ID))
	if e != nil || !ok || !strings.Contains(rawBlob, "private-mounted-access") || !strings.Contains(rawBlob, "private-mounted-refresh") {
		t.Fatal("mounted browser token absent from actual shared SecretStore")
	}
	var authJSON string
	if e = f.store.Reader.QueryRow(`SELECT auth_json FROM api_requests WHERE id=?`, saved.ID).Scan(&authJSON); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(authJSON, "private-mounted-access") || strings.Contains(authJSON, "private-mounted-refresh") {
		t.Fatal("mounted token leaked into SQLite")
	}
	executeBody, _ := json.Marshal(apiclient.ExecuteRequest{Method: "GET", URL: saved.URL, Auth: saved.Auth})
	w = call(t, f.app.handler, "POST", base+"execute", string(executeBody), token, nil)
	status(t, w, 200)
	var result apiclient.Response
	if e = json.Unmarshal(w.Body.Bytes(), &result); e != nil || result.Status != 200 || resourceHits.Load() != 1 {
		t.Fatal("actual mounted REST execution failed", e)
	}
	w = call(t, f.app.handler, "GET", callback, "", "", nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "expired") || tokenHits.Load() != 1 {
		t.Fatal("mounted callback state was not single use")
	}
}
