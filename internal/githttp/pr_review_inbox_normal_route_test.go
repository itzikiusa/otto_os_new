package githttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"sync/atomic"
	"testing"
)

// TestRepoPRReviewInboxFilterNormalRoute verifies GET /api/v1/repos/{id}/prs?state=open&review=me
// through the existing provider transport and saved account identity.
func TestRepoPRReviewInboxFilterNormalRoute(t *testing.T) {
	var userCalls, listCalls atomic.Int32
	var failUser atomic.Bool
	cache := gitservice.NewProviderPageCache()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-inbox-tok" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			userCalls.Add(1)
			if failUser.Load() {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"message":"forbidden"}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":7,"login":"Alice"}`))
		case "/repos/acme/project/pulls":
			listCalls.Add(1)
			w.Header().Set("Link", `<https://api.github.com/repos/acme/project/pulls?state=open&page=2>; rel="next"`)
			_, _ = w.Write([]byte(`[
				{"number":12,"title":"Matched by id","state":"open","draft":false,"user":{"login":"carol"},"head":{"ref":"feat/a","sha":"aaaa1111"},"base":{"ref":"main"},"updated_at":"2026-10-02T10:00:00Z","html_url":"https://github.com/acme/project/pull/12","labels":[],"requested_reviewers":[{"id":7,"login":"renamed"}]},
				{"number":11,"title":"Matched by login","state":"open","draft":false,"user":{"login":"carol"},"head":{"ref":"feat/b","sha":"bbbb2222"},"base":{"ref":"main"},"updated_at":"2026-10-02T09:00:00Z","html_url":"https://github.com/acme/project/pull/11","labels":[],"requested_reviewers":[{"id":99,"login":"alice"}]},
				{"number":9,"title":"Other reviewer","state":"open","draft":false,"user":{"login":"carol"},"head":{"ref":"feat/c","sha":"cccc3333"},"base":{"ref":"main"},"updated_at":"2026-10-02T08:00:00Z","html_url":"https://github.com/acme/project/pull/9","labels":[],"requested_reviewers":[{"id":2,"login":"bob"}]}
			]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	f := fixtureHTTP(t, func(o *Options) {
		o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
				Client: &http.Client{Transport: providerTransport{server.URL}},
				Cache:  cache,
			}), nil
		}
	})
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	if r := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Alice GH","username":"alice","token":"fixture-inbox-tok"}`, ""); r.Code != 200 {
		t.Fatalf("create account: %d %s", r.Code, r.Body.String())
	}
	repo := register(t, f)

	// 1) Invalid review filter rejected 400 with 0 upstream calls.
	if bad := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&review=someone", "", ""); bad.Code != 400 || listCalls.Load() != 0 {
		t.Fatalf("bad review filter: code=%d calls=%d", bad.Code, listCalls.Load())
	}

	// 2) review=me resolves identity via GET /user, narrows to matching requested_reviewers, preserves order & has_more.
	resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&review=me&page=1&per_page=50", "", "")
	if resp.Code != 200 {
		t.Fatalf("review=me: code=%d body=%s", resp.Code, resp.Body.String())
	}
	var page gitservice.PrListResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || len(page.Items) != 2 || page.Items[0].Number != 12 || page.Items[1].Number != 11 {
		t.Fatalf("unexpected review=me page: %+v", page)
	}
	if userCalls.Load() != 1 || listCalls.Load() != 1 {
		t.Fatalf("expected 1 user + 1 list call, got user=%d list=%d", userCalls.Load(), listCalls.Load())
	}

	// 3) Warm repeat reuses cached identity and cached page; fresh=true refetches page without extra /user call.
	if warm := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&review=me&page=1&per_page=50", "", ""); warm.Code != 200 || userCalls.Load() != 1 || listCalls.Load() != 1 {
		t.Fatalf("warm hit expected: code=%d user=%d list=%d", warm.Code, userCalls.Load(), listCalls.Load())
	}
	if fresh := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&review=me&page=1&per_page=50&fresh=true", "", ""); fresh.Code != 200 || userCalls.Load() != 1 || listCalls.Load() != 2 {
		t.Fatalf("fresh=true expected refetch: code=%d user=%d list=%d", fresh.Code, userCalls.Load(), listCalls.Load())
	}

	// 4) Uncached /user failure fails closed with 409 Conflict.
	cache = gitservice.NewProviderPageCache()
	failUser.Store(true)
	if denied := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&review=me&page=1&per_page=50", "", ""); denied.Code != 409 {
		t.Fatalf("failed /user must return 409: code=%d body=%s", denied.Code, denied.Body.String())
	}
}
