package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"strings"
	"sync/atomic"
	"testing"
)

type revocablePolicy struct {
	inner   Policy
	revoked *atomic.Bool
}

func (p revocablePolicy) Authorize(r *http.Request, a auth.Context, pattern string) error {
	if p.revoked.Load() {
		return core.Error{Kind: core.Forbidden, Detail: "requires git:view"}
	}
	return p.inner.Authorize(r, a, pattern)
}

func (p revocablePolicy) Workspace(ctx context.Context, a auth.Context, id string, min auth.Role) error {
	return p.inner.Workspace(ctx, a, id, min)
}

// TestRemoteReposGitHubInventoryNormalRoute exercises the ordinary Go/Wails
// GET /api/v1/git/accounts/{id}/remote-repos route backed by the coordinated
// githubinventory client and host-owned typed authenticated transport.
// Synthetic accounts, file-store secrets, and loopback httptest only.
func TestRemoteReposGitHubInventoryNormalRoute(t *testing.T) {
	var revoked atomic.Bool
	var activeToken atomic.Value
	activeToken.Store("fixture-gh-tok-v1")

	var calls atomic.Int32
	var trapHits atomic.Int32
	var userHits atomic.Int32
	var orgMode atomic.Value
	orgMode.Store("ok")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		wantAuth := "Bearer " + activeToken.Load().(string)
		if r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			return
		}
		if r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			t.Errorf("missing X-GitHub-Api-Version header")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/trap-page-2":
			trapHits.Add(1)
			w.WriteHeader(500)
		case "/orgs/acme/repos":
			switch orgMode.Load().(string) {
			case "ok":
				w.Header().Set("Link", `<https://api.github.com/trap-page-2?page=2>; rel="next"`)
				_, _ = w.Write([]byte(`[
					{"full_name":"acme/alpha","name":"alpha","clone_url":"https://github.com/acme/alpha.git","ssh_url":"git@github.com:acme/alpha.git","description":"first","private":true,"updated_at":"2026-10-01T00:00:00Z"},
					{"full_name":"acme/beta","name":"beta","clone_url":"https://github.com/acme/beta.git","ssh_url":"git@github.com:acme/beta.git","description":null,"private":"not-bool","updated_at":"2026-10-02T00:00:00Z"}
				]`))
			case "non-array":
				_, _ = w.Write([]byte(`{"items":[{"name":"ignored-envelope"}]}`))
			case "404":
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
			case "bad-json":
				_, _ = w.Write([]byte(`[{"full_name":`))
			}
		case "/users/acme/repos":
			userHits.Add(1)
			_, _ = w.Write([]byte(`[{"full_name":"acme/personal","name":"personal","clone_url":"https://github.com/acme/personal.git","ssh_url":"git@github.com:acme/personal.git","description":"fallback","private":false,"updated_at":"2026-10-03T00:00:00Z"}]`))
		case "/search/repositories":
			q := r.URL.Query().Get("q")
			if q == "deny org:acme" {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"message":"search forbidden"}`))
				return
			}
			if q != "C++ 100%25 org:acme" {
				t.Errorf("unexpected search query %q (raw %q)", q, r.URL.RawQuery)
			}
			w.Header().Set("Link", `<https://api.github.com/trap-page-2?page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"total_count":2,"items":[{"full_name":"acme/cpp","name":"cpp","clone_url":"https://github.com/acme/cpp.git","ssh_url":"git@github.com:acme/cpp.git","description":"match","private":true,"updated_at":"2026-10-04T00:00:00Z"}]}`))
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	f := fixtureHTTP(t, func(o *Options) {
		o.Policy = revocablePolicy{inner: o.Policy, revoked: &revoked}
		o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
				Client: &http.Client{Transport: providerTransport{server.URL}},
			}), nil
		}
	})

	// Stock loopback SSRF refusal on account creation remains intact.
	ssrf := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"gitlab","label":"Loopback","username":"u","token":"dummy","api_base_url":"https://127.0.0.1:8443"}`, "")
	if ssrf.Code != 400 {
		t.Fatalf("stock loopback api_base_url guard regressed: %d %s", ssrf.Code, ssrf.Body.String())
	}

	// Create saved GitHub account with namespace `acme` in synthetic FileStore.
	created := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Alice GH","username":"alice","token":"fixture-gh-tok-v1","namespace":"acme"}`, "")
	if created.Code != 200 || strings.Contains(created.Body.String(), "fixture-gh-tok-v1") {
		t.Fatalf("create account: %d %s", created.Code, created.Body.String())
	}
	var account gitservice.Account
	if err := json.Unmarshal(created.Body.Bytes(), &account); err != nil {
		t.Fatal(err)
	}
	oldRef := account.TokenRef

	// 1) Browse org success + single-page (trap page 2 stays unread).
	resp := request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos", "", "")
	if resp.Code != 200 {
		t.Fatalf("browse org: %d %s", resp.Code, resp.Body.String())
	}
	var items []gitservice.RemoteRepoSummary
	if err := json.Unmarshal(resp.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].FullName != "acme/alpha" || !items[0].Private || items[1].FullName != "acme/beta" || items[1].Private {
		t.Fatalf("unexpected org projection: %+v", items)
	}
	if trapHits.Load() != 0 || userHits.Load() != 0 {
		t.Fatalf("unexpected extra reads: trap=%d user=%d", trapHits.Load(), userHits.Load())
	}

	// 2) Valid non-array org JSON returns [] without user fallback.
	orgMode.Store("non-array")
	resp = request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos", "", "")
	if resp.Code != 200 || strings.TrimSpace(resp.Body.String()) != "[]" || userHits.Load() != 0 {
		t.Fatalf("non-array org: %d %s userHits=%d", resp.Code, resp.Body.String(), userHits.Load())
	}

	// 3) Stock org->user fallback on HTTP 404 and malformed org JSON.
	for _, mode := range []string{"404", "bad-json"} {
		orgMode.Store(mode)
		beforeUser := userHits.Load()
		resp = request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos", "", "")
		if resp.Code != 200 || userHits.Load() != beforeUser+1 || !strings.Contains(resp.Body.String(), `"acme/personal"`) {
			t.Fatalf("fallback (%s): %d %s userHits=%d", mode, resp.Code, resp.Body.String(), userHits.Load())
		}
	}

	// 4) Search mode preserves encoding and never falls back to /users on 403.
	resp = request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos?q=C%2B%2B+100%2525", "", "")
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"acme/cpp"`) {
		t.Fatalf("search ok: %d %s", resp.Code, resp.Body.String())
	}
	beforeCalls, beforeUser := calls.Load(), userHits.Load()
	resp = request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos?q=deny", "", "")
	if resp.Code != 403 || calls.Load() != beforeCalls+1 || userHits.Load() != beforeUser {
		t.Fatalf("search 403 must not fallback: code=%d calls=%d->%d userHits=%d->%d", resp.Code, beforeCalls, calls.Load(), beforeUser, userHits.Load())
	}

	// 5) Foreign owner and revoked grant denials emit 0 upstream calls.
	beforeCalls = calls.Load()
	foreign := request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos", "", "other")
	if foreign.Code != 403 || calls.Load() != beforeCalls {
		t.Fatalf("foreign owner: %d calls=%d->%d", foreign.Code, beforeCalls, calls.Load())
	}
	revoked.Store(true)
	ungranted := request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos", "", "")
	if ungranted.Code != 403 || calls.Load() != beforeCalls {
		t.Fatalf("revoked grant: %d calls=%d->%d", ungranted.Code, beforeCalls, calls.Load())
	}
	revoked.Store(false)

	// 6) Token rotation swaps credential in host FileStore and authenticates next browse with v2.
	orgMode.Store("ok")
	activeToken.Store("fixture-gh-tok-v2")
	rotated := request(t, f, "PATCH", "/api/v1/git/accounts/"+account.ID, `{"token":"fixture-gh-tok-v2"}`, "")
	if rotated.Code != 200 {
		t.Fatalf("rotate: %d %s", rotated.Code, rotated.Body.String())
	}
	var updated gitservice.Account
	if err := json.Unmarshal(rotated.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID != account.ID || updated.TokenRef == oldRef {
		t.Fatalf("rotation ref invariant: old=%s new=%s", oldRef, updated.TokenRef)
	}
	if _, present, _ := f.secret.Get(oldRef); present {
		t.Fatalf("old secret ref %s was not removed", oldRef)
	}
	resp = request(t, f, "GET", "/api/v1/git/accounts/"+account.ID+"/remote-repos", "", "")
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"acme/alpha"`) {
		t.Fatalf("post-rotation browse: %d %s", resp.Code, resp.Body.String())
	}

	// 7) Missing namespace returns 400 and traversal namespace is refused with 0 upstream calls.
	noNS := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"NoNS","username":"alice","token":"fixture-gh-tok-v2"}`, "")
	var noNSAcct gitservice.Account
	if err := json.Unmarshal(noNS.Body.Bytes(), &noNSAcct); err != nil {
		t.Fatal(err)
	}
	trav := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Trav","username":"alice","token":"fixture-gh-tok-v2","namespace":"../user"}`, "")
	var travAcct gitservice.Account
	if err := json.Unmarshal(trav.Body.Bytes(), &travAcct); err != nil {
		t.Fatal(err)
	}
	beforeCalls = calls.Load()
	missing := request(t, f, "GET", "/api/v1/git/accounts/"+noNSAcct.ID+"/remote-repos", "", "")
	if missing.Code != 400 || calls.Load() != beforeCalls {
		t.Fatalf("missing namespace: %d calls=%d->%d", missing.Code, beforeCalls, calls.Load())
	}
	traversal := request(t, f, "GET", "/api/v1/git/accounts/"+travAcct.ID+"/remote-repos", "", "")
	if traversal.Code != 502 || calls.Load() != beforeCalls {
		t.Fatalf("traversal namespace must be blocked before network: code=%d calls=%d->%d", traversal.Code, beforeCalls, calls.Load())
	}
	if trapHits.Load() != 0 {
		t.Fatalf("second page trap was read %d times", trapHits.Load())
	}
}
