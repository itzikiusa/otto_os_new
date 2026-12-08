package oauth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"otto/internal/apiclient"
	"otto/internal/orderedjson"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceOAuthErrorsPreferEndpointMessageAndBoundExcerpt(t *testing.T) {
	decode := func(s string) any {
		v, e := orderedjson.Decode([]byte(s))
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	if ErrorMessage(401, decode(`{"error":"invalid_client","error_description":"bad secret"}`), "") != "bad secret" || ErrorMessage(400, decode(`{"error":"invalid_grant"}`), "") != "invalid_grant" {
		t.Fatal("endpointmessage")
	}
	m := ErrorMessage(502, nil, "<html>"+strings.Repeat("x", 10000)+"</html>")
	if !strings.HasPrefix(m, "token endpoint returned 502: <html>") || !strings.HasSuffix(m, "…") || len(m) >= 400 {
		t.Fatal(m)
	}
	if !strings.Contains(ErrorMessage(200, decode(`{"ok":true}`), `{"ok":true}`), "without an access_token") {
		t.Fatal("missingaccess")
	}
	if got := ErrorMessage(401, decode(`{"error_description":null,"error":"mustnotfallback"}`), "body"); got != "token endpoint returned 401: body" {
		t.Fatal(got)
	}
}
func TestDirectActualGrantFormsAndSourceAccessTokenPresence(t *testing.T) {
	for _, grant := range []string{"client_credentials", "password", "refresh_token"} {
		t.Run(grant, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if e := r.ParseForm(); e != nil {
					t.Error(e)
				}
				if r.Form.Get("grant_type") != grant || r.Form.Get("client_id") != "client" || r.Form.Get("client_secret") != "private-client" || r.Header.Get("Accept") != "application/json" || r.Header.Get("User-Agent") != "Otto-ApiClient/1.0" || r.Header.Get("Accept-Encoding") != "" {
					t.Error("directformheaders")
				}
				if grant == "password" && r.Form.Get("password") != "private-password" {
					t.Error("password")
				}
				if grant == "refresh_token" && r.Form.Get("refresh_token") != "private-refresh" {
					t.Error("refresh")
				}
				_, _ = w.Write([]byte(`{"access_token":null,"n":18446744073709551615}`))
			}))
			defer peer.Close()
			f := flowFixture(t, peer.URL)
			reply, e := f.s.Token(context.Background(), "w", f.user, false, TokenRequest{Grant: grant, TokenURL: peer.URL, ClientID: "client", ClientSecret: "private-client", Password: "private-password", RefreshToken: "private-refresh"})
			if e != nil {
				t.Fatal(e)
			}
			raw, _ := orderedjson.Marshal(reply)
			if !strings.Contains(string(raw), `"access_token":null`) || !strings.Contains(string(raw), `18446744073709551615`) {
				t.Fatal(string(raw))
			}
		})
	}
}
func TestDirectBindingConfirmationPrecedesSecretReadAndAgentCannotConfirm(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"private-fixture"}`))
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	marker := map[string]any{"$secret": apiclient.RequestSecretRef(f.request.ID)}
	req := TokenRequest{Grant: "client_credentials", TokenURL: strings.Replace(peer.URL, "127.0.0.1", "localhost", 1), ClientSecret: marker}
	for _, agent := range []bool{false, true} {
		req.ConfirmNewHost = agent
		if _, e := f.s.Token(context.Background(), "w", f.user, agent, req); e == nil || !strings.Contains(e.Error(), "needs_confirm=new_host") {
			t.Fatal("hostconfirmation", e)
		}
	}
	if hits.Load() != 0 {
		t.Fatal("unconfirmedcredentialssent")
	}
	req.ConfirmNewHost = true
	if _, e := f.s.Token(context.Background(), "w", f.user, false, req); e != nil {
		t.Fatal(e)
	}
	if hits.Load() != 1 {
		t.Fatal("confirmedrequestnotexecuted")
	}
}
func TestDirectNoRedirectBoundedFailureAndSecretScrubbing(t *testing.T) {
	for _, mode := range []string{"redirect", "large", "error"} {
		t.Run(mode, func(t *testing.T) {
			var final atomic.Int32
			dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				final.Add(1)
				_, _ = w.Write([]byte(`{"access_token":"forbidden"}`))
			}))
			defer dest.Close()
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "redirect":
					http.Redirect(w, r, dest.URL, 307)
				case "large":
					_, _ = w.Write([]byte(strings.Repeat("x", DirectBodyLimit*2)))
				default:
					w.WriteHeader(401)
					_, _ = w.Write([]byte(`{"error_description":"bad private-client and private-password"}`))
				}
			}))
			defer peer.Close()
			f := flowFixture(t, peer.URL)
			_, e := f.s.Token(context.Background(), "w", f.user, false, TokenRequest{Grant: "password", TokenURL: peer.URL, ClientSecret: "private-client", Password: "private-password"})
			if e == nil {
				t.Fatal("failureaccepted")
			}
			if strings.Contains(e.Error(), "private-client") || strings.Contains(e.Error(), "private-password") || len(e.Error()) > 500 {
				t.Fatal("errorprivacyorbound")
			}
			if final.Load() != 0 {
				t.Fatal("redirectfollowed")
			}
		})
	}
}

type staticResolver func(context.Context, string, string) ([]netip.Addr, error)

func (fn staticResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return fn(ctx, network, host)
}

func TestDirectSSRFBlocksPrivateMetadataDaemonPortAndNonHTTPSchemes(t *testing.T) {
	f := flowFixture(t, "http://127.0.0.1:9/token")
	f.s.guard.Resolver = staticResolver(func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "xn--bcher-kva.example":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case "meta.example":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		case "v6meta.example":
			return []netip.Addr{netip.MustParseAddr("fd00:ec2::254")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
	})

	// Strict mode (allow_local=false) blocks loopback, private, numeric IPv4, IPv4-mapped IPv6, metadata, and IDNA resolving private.
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{}' WHERE id='w'`); e != nil {
		t.Fatal(e)
	}
	for _, target := range []string{
		"http://127.0.0.1:9/token",
		"http://2130706433/token",
		"http://[::ffff:127.0.0.1]/token",
		"https://10.0.0.1/token",
		"https://169.254.169.254/token",
		"https://bücher.example/token",
	} {
		if _, e := f.s.Token(context.Background(), "w", f.user, false, TokenRequest{Grant: "client_credentials", TokenURL: target}); e == nil {
			t.Fatalf("strict mode accepted blocked token_url %q", target)
		}
	}

	// allow_local=true still blocks cloud-metadata/link-local, DNS-resolved metadata, daemon ports, and non-HTTP(S) schemes.
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id='w'`); e != nil {
		t.Fatal(e)
	}
	for _, target := range []string{
		"http://169.254.169.254/latest/meta-data",
		"http://2852039166/latest/meta-data",
		"http://169.254.170.2/v2/credentials",
		"http://100.100.100.200/latest",
		"http://192.0.0.192/opc/v2",
		"http://[::ffff:169.254.169.254]/latest",
		"http://[64:ff9b::169.254.169.254]/latest",
		"http://[fd00:ec2::254]/latest",
		"http://[fe80::1]/token",
		"https://meta.example/token",
		"https://v6meta.example/token",
		"http://127.0.0.1:7700/api/v1/workspaces",
		"http://127.0.0.1:7711/api/v1/workspaces",
		"http://localhost:7711/api/v1/workspaces",
		"wss://auth.example/token",
		"file:///etc/passwd",
		"ftp://127.0.0.1/token",
	} {
		if _, e := f.s.Token(context.Background(), "w", f.user, false, TokenRequest{Grant: "client_credentials", TokenURL: target}); e == nil {
			t.Fatalf("allow_local accepted forbidden token_url %q", target)
		}
	}
}

func TestDirectScrubsURLEncodedAndRefreshSecretsOnEchoedError(t *testing.T) {
	const (
		clientSecret = "cli+sec/ret=42"
		password     = "p@ss word"
		refreshToken = "ref/tok+99"
	)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(400)
		_, _ = w.Write([]byte("echoed form: " + string(body)))
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	for _, tc := range []struct {
		name string
		req  TokenRequest
		raw  []string
	}{
		{
			name: "password_encoded",
			req:  TokenRequest{Grant: "password", TokenURL: peer.URL, ClientID: "cid", ClientSecret: clientSecret, Username: "alice", Password: password},
			raw:  []string{clientSecret, formEncode(clientSecret), password, formEncode(password)},
		},
		{
			name: "refresh_encoded",
			req:  TokenRequest{Grant: "refresh_token", TokenURL: peer.URL, ClientID: "cid", ClientSecret: clientSecret, RefreshToken: refreshToken},
			raw:  []string{clientSecret, formEncode(clientSecret), refreshToken, formEncode(refreshToken)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, e := f.s.Token(context.Background(), "w", f.user, false, tc.req)
			if e == nil {
				t.Fatal("expected error")
			}
			for _, needle := range tc.raw {
				if strings.Contains(e.Error(), needle) {
					t.Fatalf("error leaked secret %q in %q", needle, e.Error())
				}
			}
		})
	}
}

func TestDirectRefreshGrantResolvesStoredSecretMarkersAndEnforcesHostBinding(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_secret") != "stored-cli-sec" || r.Form.Get("refresh_token") != "stored-ref-tok" {
			t.Errorf("unexpected refresh form: %v", r.Form)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"refreshed-access","token_type":"Bearer"}`))
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	saved, e := f.repo.SaveSecureRequest(context.Background(), "w", "", apiclient.UpsertRequest{
		Name:   "RefreshOAuth",
		Method: "GET",
		URL:    "https://api.example/resource",
		Auth: map[string]any{
			"type":          "oauth2",
			"grant":         "refresh_token",
			"token_url":     peer.URL,
			"client_id":     "cid",
			"client_secret": "stored-cli-sec",
			"refresh_token": "stored-ref-tok",
		},
	}, f.secrets)
	if e != nil {
		t.Fatal(e)
	}
	marker := map[string]any{"$secret": apiclient.RequestSecretRef(saved.ID)}
	if _, e = f.s.Token(context.Background(), "w", f.user, false, TokenRequest{
		Grant:        "refresh_token",
		TokenURL:     peer.URL,
		ClientID:     "cid",
		ClientSecret: marker,
		RefreshToken: marker,
	}); e != nil {
		t.Fatal(e)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 bound refresh hit, got %d", hits.Load())
	}
	unboundURL := strings.Replace(peer.URL, "127.0.0.1", "localhost", 1)
	if _, e = f.s.Token(context.Background(), "w", f.user, false, TokenRequest{
		Grant:        "refresh_token",
		TokenURL:     unboundURL,
		ClientID:     "cid",
		RefreshToken: marker,
	}); e == nil || !strings.Contains(e.Error(), "needs_confirm=new_host") {
		t.Fatalf("expected unbound refresh host conflict, got %v", e)
	}
	if hits.Load() != 1 {
		t.Fatalf("unbound refresh hit peer: %d", hits.Load())
	}
}
