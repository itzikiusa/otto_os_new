package oauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/identity"
	"otto/internal/netguard"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type privateFlow struct {
	s       *Service
	store   *state.Store
	secrets *secrets.FileStore
	repo    *apiclient.Repository
	user    identity.User
	request apiclient.Request
}

func flowFixture(t *testing.T, tokenURL string) *privateFlow {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = store.Close() })
	u, e := identity.New(store).Create(ctx, "oauth-owner", "private-fixture-hash", "Owner", false)
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at,settings_json)VALUES('w','OAuth',?,'2026-01-01T00:00:00Z','{"api_client":{"allow_local":true}}')`, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	_, e = store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w',?,'editor')`, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	secret := secrets.NewFileStore(t.TempDir())
	repo := apiclient.NewRepository(store)
	q, e := repo.SaveSecureRequest(ctx, "w", "", apiclient.UpsertRequest{Name: "PrivateOAuth", Method: "GET", URL: "https://api.example", Auth: map[string]any{"type": "oauth2", "grant": "authorization_code", "authorization_url": "https://auth.example/start?keep=one&keep=two&client_id=bad&state=bad&scope=bad#ignored", "token_url": tokenURL, "client_id": "client *", "client_secret": "private-client", "scope": "read write"}}, secret)
	if e != nil {
		t.Fatal(e)
	}
	s, e := New(Options{Context: ctx, Store: store, Secrets: secret, Guard: &netguard.Guard{}, BaseURL: "http://127.0.0.1:7711/"})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return &privateFlow{s, store, secret, repo, u, q}
}
func TestBrowserActualPKCEOneUsePersistenceAndStatusPrivacy(t *testing.T) {
	var hits atomic.Int32
	var verifier string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if e := r.ParseForm(); e != nil {
			t.Error(e)
		}
		verifier = r.Form.Get("code_verifier")
		if len(verifier) != 43 || r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_secret") != "private-client" || r.Form.Get("redirect_uri") != "http://127.0.0.1:7711/api/v1/api-client/oauth2/callback" {
			t.Error("formcontract")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"private-access","refresh_token":"private-refresh","token_type":"Bearer"}`))
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	u, e := url.Parse(start.AuthorizationURL)
	if e != nil {
		t.Fatal(e)
	}
	if start.ExpiresIn != 600 || u.Fragment != "" || len(u.Query()["state"]) != 1 || u.Query().Get("state") != start.FlowID || u.Query().Get("client_id") != "client *" || strings.Join(u.Query()["keep"], ",") != "one,two" || u.Query().Get("scope") != "read write" || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatal("authorizationURL", u)
	}
	code := "private-code"
	done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
	if !ok {
		t.Fatal("claim")
	}
	if success := <-done; !success {
		status, _ := f.s.Status(context.Background(), "w", f.user, start.FlowID)
		t.Fatal("exchange", status)
	}
	if u.Query().Get("code_challenge") != Challenge(verifier) || hits.Load() != 1 {
		t.Fatal("PKCE")
	}
	if _, ok = f.s.BeginCallback(start.FlowID, &code, nil); ok {
		t.Fatal("replay")
	}
	status, e := f.s.Status(context.Background(), "w", f.user, start.FlowID)
	if e != nil || status.Status != "completed" || status.Error != nil || status.RequestID != f.request.ID {
		t.Fatal(status, e)
	}
	raw, _ := json.Marshal(status)
	if strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "verifier") {
		t.Fatal("statusleak")
	}
	q, e := f.repo.GetRequest(context.Background(), "w", f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	a := q.Auth.(map[string]any)
	if ref, ok := apiclient.MarkerRef(a["access_token"]); !ok || ref != apiclient.RequestSecretRef(q.ID) {
		t.Fatal("tokennotstoredasref")
	}
	blob, _, e := f.secrets.Get(apiclient.RequestSecretRef(q.ID))
	if e != nil || !strings.Contains(blob, "private-access") {
		t.Fatal("credentialnotpersisted", e)
	}
}
func TestBrowserReloadsActorAndRefusesRacedCredentialPublication(t *testing.T) {
	for _, kind := range []string{"disabled", "role", "feature", "auth", "secret", "revision"} {
		t.Run(kind, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var hits atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				close(entered)
				<-release
				_, _ = w.Write([]byte(`{"access_token":"must-not-persist"}`))
			}))
			defer peer.Close()
			f := flowFixture(t, peer.URL)
			start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
			if e != nil {
				t.Fatal(e)
			}
			if kind == "disabled" {
				_, e = f.store.Writer.Exec(`UPDATE users SET disabled=1 WHERE id=?`, f.user.ID)
				if e != nil {
					t.Fatal(e)
				}
			}
			code := "code"
			done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
			if !ok {
				t.Fatal("claim")
			}
			if kind != "disabled" {
				select {
				case <-entered:
				case <-time.After(time.Second):
					t.Fatal("peer")
				}
				switch kind {
				case "role":
					_, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='viewer' WHERE user_id=?`, f.user.ID)
				case "feature":
					e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), f.user.ID, []access.Grant{})
				case "auth":
					_, e = f.store.Writer.Exec(`UPDATE api_requests SET auth_json='{"type":"oauth2"}' WHERE id=?`, f.request.ID)
				case "secret":
					e = f.secrets.Put(apiclient.RequestSecretRef(f.request.ID), `{"client_secret":"changed-private"}`)
				case "revision":
					_, e = f.store.Writer.Exec(`UPDATE api_requests SET updated_at='2026-01-01T00:00:00Z' WHERE id=?`, f.request.ID)
				}
				if e != nil {
					t.Fatal(e)
				}
			}
			close(release)
			if success := <-done; success {
				t.Fatal("revokedexchangeaccepted")
			}
			f.s.mu.Lock()
			status := *f.s.flows[start.FlowID]
			f.s.mu.Unlock()
			if status.status != "failed" || status.error == nil {
				t.Fatal("failed exchange not settled")
			}
			raw, _, _ := f.secrets.Get(apiclient.RequestSecretRef(f.request.ID))
			if strings.Contains(raw, "must-not-persist") {
				t.Fatal("failedexchangeoverwrotecredentials")
			}
			if kind == "disabled" && hits.Load() != 0 {
				t.Fatal("disabledactorcontactedpeer")
			}
		})
	}
}
func TestBrowserOwnerPrivacyAndAllowLocalIsActualWorkspaceSetting(t *testing.T) {
	f := flowFixture(t, "http://127.0.0.1:9/token")
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{}' WHERE id='w'`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.s.Start(context.Background(), "w", f.user, f.request.ID); e == nil {
		t.Fatal("localendpointacceptedwithoutoptin")
	}
	if _, e := f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id='w'`); e != nil {
		t.Fatal(e)
	}
	start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	other, e := identity.New(f.store).Create(context.Background(), "other", "private-fixture-hash", "Other", true)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.s.Status(context.Background(), "w", other, start.FlowID); e == nil {
		t.Fatal("foreignrootflowvisible")
	}
	if _, e = f.s.Status(context.Background(), "wrong", f.user, start.FlowID); e == nil {
		t.Fatal("foreignworkspaceflowvisible")
	}
}

func TestBrowserProviderHeadersUseSourceReqwestConfiguration(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "" || r.Header.Get("Accept-Encoding") != "" || r.Header.Get("Accept") != "*/*" {
			t.Errorf("browserproviderheaders UA=%q AE=%q Accept=%q", r.Header.Get("User-Agent"), r.Header.Get("Accept-Encoding"), r.Header.Get("Accept"))
		}
		_, _ = w.Write([]byte(`{"access_token":"private-fixture"}`))
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	code := "code"
	done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
	if !ok || !<-done {
		t.Fatal("exchange")
	}
}

func TestBrowserStatusErrorUsesCanonicalReasonNotProviderText(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 401 provider-private-echo\r\nContent-Length: 0\r\n\r\n")
		_ = buf.Flush()
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	code := "code"
	done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
	if !ok || <-done {
		t.Fatal("badstatusaccepted")
	}
	status, e := f.s.Status(context.Background(), "w", f.user, start.FlowID)
	if e != nil || status.Error == nil || *status.Error != "Token endpoint returned HTTP 401 Unauthorized" {
		t.Fatal(status, e)
	}
}

func TestSourceBrowserCanonicalHTTPStatusPhrases(t *testing.T) {
	for _, c := range []struct {
		code int
		want string
	}{{413, "413 Payload Too Large"}, {414, "414 URI Too Long"}, {416, "416 Range Not Satisfiable"}, {499, "499 <unknown status code>"}} {
		if got := statusDisplay(c.code); got != c.want {
			t.Errorf("%d got%q want%q", c.code, got, c.want)
		}
	}
}

func TestBrowserSourceResponseLimitAndNoRedirect(t *testing.T) {
	for _, mode := range []string{"redirect", "limit", "invalid", "missing"} {
		t.Run(mode, func(t *testing.T) {
			var redirected atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				redirected.Add(1)
				_, _ = w.Write([]byte(`{"access_token":"must-not-reach"}`))
			}))
			defer target.Close()
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "redirect":
					http.Redirect(w, r, target.URL, 307)
				case "limit":
					_, _ = w.Write([]byte(strings.Repeat(" ", BrowserBodyLimit+1)))
				case "invalid":
					_, _ = w.Write([]byte(`{"access_token":"\ud800"}`))
				default:
					_, _ = w.Write([]byte(`{"access_token":null}`))
				}
			}))
			defer peer.Close()
			f := flowFixture(t, peer.URL)
			start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
			if e != nil {
				t.Fatal(e)
			}
			code := "code"
			done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
			if !ok || <-done {
				t.Fatal("badresponseaccepted")
			}
			if redirected.Load() != 0 {
				t.Fatal("browserredirectfollowed")
			}
			status, e := f.s.Status(context.Background(), "w", f.user, start.FlowID)
			if e != nil || status.Error == nil {
				t.Fatal(status, e)
			}
			expected := map[string]string{"redirect": "Token endpoint returned HTTP 307 Temporary Redirect", "limit": "Token response exceeds 1 MiB", "invalid": "Token endpoint returned invalid JSON", "missing": "Token endpoint returned no access token"}[mode]
			if *status.Error != expected {
				t.Fatal(*status.Error, expected)
			}
		})
	}
}
func TestBrowserCloseCancelsAndJoinsAdmittedExchange(t *testing.T) {
	entered := make(chan struct{})
	finished := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(entered)
		<-r.Context().Done()
		close(finished)
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	start, e := f.s.Start(context.Background(), "w", f.user, f.request.ID)
	if e != nil {
		t.Fatal(e)
	}
	code := "code"
	done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
	if !ok {
		t.Fatal("claim")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("noexchange")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = f.s.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("exchangeunjoined")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("transportnotcanceled")
	}
	if _, e = f.s.Start(context.Background(), "w", f.user, f.request.ID); e == nil {
		t.Fatal("closedadmission")
	}
	if _, e = f.store.Reader.Exec("SELECT 1"); e != nil {
		t.Fatal("borrowedstoreclosed")
	}
}

func TestBrowserMalformedStoredJSONCannotStartAuthorization(t *testing.T) {
	for _, column := range []string{"headers_json", "query_json", "auth_json", "extras_json"} {
		t.Run(column, func(t *testing.T) {
			f := flowFixture(t, "http://127.0.0.1:9/token")
			if _, e := f.store.Writer.Exec("UPDATE api_requests SET "+column+"=? WHERE id=?", "{", f.request.ID); e != nil {
				t.Fatal(e)
			}
			if _, e := f.s.Start(context.Background(), "w", f.user, f.request.ID); e == nil || !strings.Contains(e.Error(), "bad json column:") {
				t.Fatal("sourcebadjsoncolumnnotrefused", e)
			}
		})
	}
}
func TestSourceTokenEndpointBindingUsesWHATWGHostIdentity(t *testing.T) {
	for _, c := range []struct {
		saved, target string
		bound         bool
	}{{"https://auth.test/oauth/token", "https://auth.test/oauth/token", true}, {"https://auth.test/oauth/token", "https://AUTH.test/v2/token", true}, {"https://auth.test/oauth/token", "https://attacker.example/token", false}, {"", "https://attacker.example/token", false}, {"{{AUTH}}/token", "{{AUTH}}/token", true}, {"https://0x7f000001/oauth", "https://127.0.0.1/v2", true}, {"https://éxample.test/token", "https://xn--xample-9ua.test/v2", true}} {
		if got := apiclient.OAuthTokenURLBound(c.saved, c.target); got != c.bound {
			t.Fatal(c, got)
		}
	}
}

// A synchronous SecretStore is borrowed and may not observe context. Shutdown
// must retain its admitted operation until it returns, even after a deadline.
type blockedOAuthStore struct {
	secrets.SecretStore
	entered, release chan struct{}
}

func (s *blockedOAuthStore) Get(key string) (string, bool, error) {
	close(s.entered)
	<-s.release
	return s.SecretStore.Get(key)
}
func TestBrowserCloseDeadlineRetainsBlockedSecretReadUntilRejoin(t *testing.T) {
	f := flowFixture(t, "http://127.0.0.1:1/token")
	blocked := &blockedOAuthStore{SecretStore: f.secrets, entered: make(chan struct{}), release: make(chan struct{})}
	f.s.secrets = blocked
	started := make(chan error, 1)
	go func() { _, err := f.s.Start(context.Background(), "w", f.user, f.request.ID); started <- err }()
	select {
	case <-blocked.entered:
	case <-time.After(time.Second):
		t.Fatal("secretreadnotadmitted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := f.s.Close(ctx); err != context.DeadlineExceeded {
		t.Fatalf("deadline %v", err)
	}
	if _, err := f.s.Start(context.Background(), "w", f.user, f.request.ID); err == nil {
		t.Fatal("closedadmission")
	}
	select {
	case <-f.s.done:
		t.Fatal("borrowedreadnotjoined")
	default:
	}
	close(blocked.release)
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("closedflowpublished")
		}
	case <-time.After(time.Second):
		t.Fatal("readnotreleased")
	}
	joined, cancelJoined := context.WithTimeout(context.Background(), time.Second)
	defer cancelJoined()
	if err := f.s.Close(joined); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Reader.Exec("SELECT 1"); err != nil {
		t.Fatal("borrowedstoreclosed")
	}
}

func TestBrowserSSRFBlocksMetadataDaemonPortNonHTTPSchemeAndDNSRebind(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		authURL  string
		tokenURL string
	}{
		{"wss_token", "https://auth.example/start", "wss://auth.example/token"},
		{"grpcs_token", "https://auth.example/start", "grpcs://auth.example/token"},
		{"plain_http_auth", "http://auth.example/start", "https://auth.example/token"},
		{"plain_http_token", "https://auth.example/start", "http://auth.example/token"},
		{"metadata_v4_allow_local", "https://auth.example/start", "https://169.254.169.254/token"},
		{"metadata_v6_imds_allow_local", "https://auth.example/start", "https://[fd00:ec2::254]/token"},
		{"daemon_port_allow_local", "https://auth.example/start", "http://127.0.0.1:7711/token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := flowFixture(t, tc.tokenURL)
			q, err := f.repo.SaveSecureRequest(ctx, "w", "", apiclient.UpsertRequest{
				Name:   tc.name,
				Method: "GET",
				URL:    "https://api.example",
				Auth: map[string]any{
					"type":              "oauth2",
					"grant":             "authorization_code",
					"authorization_url": tc.authURL,
					"token_url":         tc.tokenURL,
					"client_id":         "cid",
				},
			}, f.secrets)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.s.Start(ctx, "w", f.user, q.ID); err == nil {
				t.Fatalf("Start accepted %s", tc.name)
			}
		})
	}

	// DNS resolving to cloud metadata during browser exchange is refused even with allow_local=true.
	f := flowFixture(t, "https://meta-rebind.example/token")
	f.s.guard.Resolver = staticResolver(func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
	})
	start, err := f.s.Start(ctx, "w", f.user, f.request.ID)
	if err != nil {
		t.Fatal(err)
	}
	code := "pkce-code"
	done, ok := f.s.BeginCallback(start.FlowID, &code, nil)
	if !ok {
		t.Fatal("claim")
	}
	if <-done {
		t.Fatal("metadata DNS resolution accepted during browser exchange")
	}
	status, err := f.s.Status(ctx, "w", f.user, start.FlowID)
	if err != nil || status.Error == nil || *status.Error != "Token endpoint resolves to a blocked address" {
		t.Fatalf("unexpected status: %+v err=%v", status, err)
	}
}

func TestBrowserCallbackDeclinedAndMissingCodeClearVerifierWithoutTokenCall(t *testing.T) {
	var hits atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"access_token":"must-not-issue"}`))
	}))
	defer peer.Close()
	f := flowFixture(t, peer.URL)
	ctx := context.Background()

	// 1. Provider decline clears verifier and makes 0 token calls.
	start1, err := f.s.Start(ctx, "w", f.user, f.request.ID)
	if err != nil {
		t.Fatal(err)
	}
	declined := "access_denied"
	done1, ok := f.s.BeginCallback(start1.FlowID, nil, &declined)
	if !ok || <-done1 {
		t.Fatal("declined callback accepted")
	}
	status1, err := f.s.Status(ctx, "w", f.user, start1.FlowID)
	if err != nil || status1.Status != "failed" || status1.Error == nil || !strings.Contains(*status1.Error, "declined") {
		t.Fatalf("unexpected decline status: %+v err=%v", status1, err)
	}
	f.s.mu.Lock()
	v1 := f.s.flows[start1.FlowID].verifier
	f.s.mu.Unlock()
	if v1 != "" {
		t.Fatalf("verifier retained after provider decline: %q", v1)
	}

	// 2. Missing code clears verifier and makes 0 token calls.
	start2, err := f.s.Start(ctx, "w", f.user, f.request.ID)
	if err != nil {
		t.Fatal(err)
	}
	done2, ok := f.s.BeginCallback(start2.FlowID, nil, nil)
	if !ok || <-done2 {
		t.Fatal("missing-code callback accepted")
	}
	status2, err := f.s.Status(ctx, "w", f.user, start2.FlowID)
	if err != nil || status2.Status != "failed" || status2.Error == nil || !strings.Contains(*status2.Error, "no authorization code") {
		t.Fatalf("unexpected missing-code status: %+v err=%v", status2, err)
	}
	f.s.mu.Lock()
	v2 := f.s.flows[start2.FlowID].verifier
	f.s.mu.Unlock()
	if v2 != "" {
		t.Fatalf("verifier retained after missing code: %q", v2)
	}
	if hits.Load() != 0 {
		t.Fatalf("token endpoint contacted on decline/missing-code: hits=%d", hits.Load())
	}
}
