package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"sync/atomic"
	"testing"
)

func TestPRReviewerRequestAndRemovalAttributionAllProviders(t *testing.T) {
	// GitHub: requested_reviewers + CHANGES_REQUESTED preserved across COMMENTED + removal via PUT /reviewers
	t.Run("github", func(t *testing.T) {
		f := fixtureHTTP(t)
		var removed atomic.Bool
		cache := gitservice.NewProviderPageCache()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && r.URL.Path == "/user":
				io.WriteString(w, `{"id":1,"login":"alice"}`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/pulls/5":
				if !removed.Load() {
					io.WriteString(w, `{"number":5,"title":"GH Rev","state":"open","user":{"login":"alice"},"head":{"ref":"f","sha":"s1"},"base":{"ref":"main"},"requested_reviewers":[{"login":"carol","avatar_url":"https://gh.example/c.png"}]}`)
					return
				}
				io.WriteString(w, `{"number":5,"title":"GH Rev","state":"open","user":{"login":"alice"},"head":{"ref":"f","sha":"s1"},"base":{"ref":"main"},"requested_reviewers":[{"login":"dave"}]}`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/issues/5/comments":
				io.WriteString(w, `[]`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/pulls/5/comments":
				io.WriteString(w, `[]`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/pulls/5/reviews":
				io.WriteString(w, `[{"user":{"login":"bob"},"state":"CHANGES_REQUESTED","submitted_at":"2026-12-06T10:00:00Z"},{"user":{"login":"bob"},"state":"COMMENTED","submitted_at":"2026-12-06T10:01:00Z"}]`)
			case r.Method == "POST" && r.URL.Path == "/repos/acme/app/pulls/5/requested_reviewers":
				io.WriteString(w, `{}`)
			case r.Method == "DELETE" && r.URL.Path == "/repos/acme/app/pulls/5/requested_reviewers":
				removed.Store(true)
				io.WriteString(w, `{}`)
			case r.Method == "POST" && r.URL.Path == "/graphql":
				io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`)
			case r.URL.Path == "/repos/acme/app/commits/s1/check-runs":
				io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
			case r.URL.Path == "/repos/acme/app/commits/s1/status":
				io.WriteString(w, `{"state":"pending","statuses":[]}`)
			default:
				t.Errorf("unexpected GH request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: cache}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/app.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"t"}`, "")
		repo := register(t, f)

		r1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/5", "", "")
		var d1 gitservice.PrDetail
		if r1.Code != 200 || json.Unmarshal(r1.Body.Bytes(), &d1) != nil || len(d1.Reviewers) != 2 {
			t.Fatalf("expected bob (changes_requested) + carol (pending), got code=%d reviewers=%+v", r1.Code, d1.Reviewers)
		}
		if d1.Reviewers[0].Name != "bob" || !d1.Reviewers[0].ChangesRequested || d1.Reviewers[1].Name != "carol" || d1.Reviewers[1].Approved {
			t.Fatalf("unexpected initial GH reviewer attribution: %+v", d1.Reviewers)
		}
		if edit := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/5/reviewers", `{"add":["dave"],"remove":["carol"]}`, ""); edit.Code != 204 {
			t.Fatalf("PUT reviewers: %d %s", edit.Code, edit.Body.String())
		}
		r2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/5?fresh=true", "", "")
		var d2 gitservice.PrDetail
		if r2.Code != 200 || json.Unmarshal(r2.Body.Bytes(), &d2) != nil || len(d2.Reviewers) != 2 || d2.Reviewers[1].Name != "dave" {
			t.Fatalf("expected dave replacing carol after refresh, got %+v", d2.Reviewers)
		}
	})
}
