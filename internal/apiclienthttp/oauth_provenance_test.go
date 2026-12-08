package apiclienthttp

import (
	"net/http"
	"net/http/httptest"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIndependentOAuthNonASCIIProvenanceHeaderMatchesSource(t *testing.T) {
	for _, header := range []string{"X-Otto-Agent", "X-Otto-Session"} {
		t.Run(header, func(t *testing.T) {
			var hits atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Write([]byte(`{"access_token":"private-review-access"}`))
			}))
			defer peer.Close()
			f := privateOAuthHTTP(t, "https://saved.example.invalid/token")
			body := `{"grant":"client_credentials","token_url":"` + peer.URL + `","client_secret":{"$secret":"` + apiclient.RequestSecretRef(f.request.ID) + `"},"confirm_new_host":true}`
			r := httptest.NewRequest("POST", "/api/v1/workspaces/w/api-client/oauth2/token", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+f.tokens["editor"])
			r.Header.Set(header, string([]byte{0xff}))
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Errorf("source HeaderValue.to_str rejects nonASCII provenance, leaving ordinary human confirmation: got%d", w.Code)
			}
			if hits.Load() != 1 {
				t.Errorf("source-confirmed token request was not delivered: hits%d", hits.Load())
			}
		})
	}
}

func TestOAuthProvenanceUsesPinnedHeaderValueToStrByteSet(t *testing.T) {
	for i := 0; i <= 255; i++ {
		r := httptest.NewRequest("GET", "/", nil)
		raw := "x" + string([]byte{byte(i)}) + "y"
		r.Header.Set("X-Otto-Agent", raw)
		got := requestProvenance(r)
		valid := i >= 32 && i < 127 || i == 9
		if got.Agent != valid {
			t.Fatalf("byte %02x source visible=%v agent=%v", i, valid, got.Agent)
		}
		if valid && (got.Via == nil || *got.Via != raw) {
			t.Fatal("valid attribution changed")
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Otto-Session", " \t session \t ")
	r.Header.Set("X-Otto-Agent", "executor")
	got := requestProvenance(r)
	if !got.Agent || got.SessionID == nil || *got.SessionID != "session" || got.Via != nil {
		t.Fatal("source session precedence/trim")
	}
}

func TestOAuthTokenMCPAgentCredentialsCannotConfirmNewHost(t *testing.T) {
	sid := "mcp-sess-1"
	for _, tc := range []struct {
		name string
		ctx  func(auth.Context) auth.Context
	}{
		{"mcp_session", func(a auth.Context) auth.Context { a.MCPSessionID = &sid; return a }},
		{"mcp_internal", func(a auth.Context) auth.Context { a.MCPInternal = true; return a }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"access_token":"must-not-issue"}`))
			}))
			defer peer.Close()
			f := privateOAuthHTTP(t, "https://saved.example.invalid/token")
			h, err := NewOAuth(OAuthOptions{
				Store:   f.store,
				Service: f.service,
				Resolve: func(*http.Request) (auth.Context, error) {
					return tc.ctx(auth.Context{RealUser: f.users["editor"], EffectiveUser: f.users["editor"]}), nil
				},
				Policy: oauthHTTPPolicy{f.store},
			})
			if err != nil {
				t.Fatal(err)
			}
			body := `{"grant":"client_credentials","token_url":"` + peer.URL + `","client_secret":{"$secret":"` + apiclient.RequestSecretRef(f.request.ID) + `"},"confirm_new_host":true}`
			r := httptest.NewRequest("POST", "/api/v1/workspaces/w/api-client/oauth2/token", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 409 || !strings.Contains(w.Body.String(), "needs_confirm=new_host") || !strings.Contains(w.Body.String(), "agent credentials cannot confirm") {
				t.Fatalf("expected 409 agent non-confirm, got %d %s", w.Code, w.Body.String())
			}
			if hits.Load() != 0 {
				t.Fatalf("unbound secret sent to peer: hits=%d", hits.Load())
			}
		})
	}
}
