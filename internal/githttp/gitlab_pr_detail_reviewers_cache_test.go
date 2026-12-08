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

func TestGitLabPRDetailPendingReviewersAndCache(t *testing.T) {
	f := fixtureHTTP(t)
	var mrFetches atomic.Int32
	var phase atomic.Int32
	cache := gitservice.NewProviderPageCache()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "tok-gl-27" {
			t.Errorf("missing gitlab auth header: %v", r.Header)
		}
		switch r.URL.EscapedPath() {
		case "/api/v4/user":
			io.WriteString(w, `{"id":10,"username":"alice"}`)
		case "/api/v4/projects/acme%2Fproject/merge_requests/7":
			mrFetches.Add(1)
			if phase.Load() == 0 {
				io.WriteString(w, `{"iid":7,"title":"GL Detail","state":"opened","description":"MR body","author":{"name":"Alice"},"source_branch":"feat","target_branch":"main","web_url":"https://gitlab.example/acme/project/-/merge_requests/7","sha":"sha1","merge_status":"can_be_merged","reviewers":[{"name":"Bob Approver","username":"bob","avatar_url":"https://gitlab.example/bob.png"},{"name":"Carol Pending","username":"carol","avatar_url":"https://gitlab.example/carol.png"}]}`)
				return
			}
			io.WriteString(w, `{"iid":7,"title":"GL Detail","state":"opened","description":"MR body","author":{"name":"Alice"},"source_branch":"feat","target_branch":"main","web_url":"https://gitlab.example/acme/project/-/merge_requests/7","sha":"sha1","merge_status":"can_be_merged","reviewers":[{"name":"Bob Approver","username":"bob"},{"name":"Dave Fresh","username":"dave"}]}`)
		case "/api/v4/projects/acme%2Fproject/merge_requests/7/discussions":
			io.WriteString(w, `[]`)
		case "/api/v4/projects/acme%2Fproject/merge_requests/7/approvals":
			io.WriteString(w, `{"approved_by":[{"user":{"name":"Bob Approver","username":"bob","avatar_url":"https://gitlab.example/bob.png"}}]}`)
		case "/api/v4/projects/acme%2Fproject/merge_requests/7/pipelines":
			io.WriteString(w, `[]`)
		default:
			t.Errorf("unexpected gitlab request: %s %s", r.Method, r.URL.EscapedPath())
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	baseURL := server.URL
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGitlab(token, &baseURL, gitservice.ProviderHTTPOptions{
			Client: server.Client(),
			Cache:  cache,
		}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/project.git")
	if acct := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"gitlab","label":"Alice GL","username":"alice","token":"tok-gl-27"}`, ""); acct.Code != 200 {
		t.Fatalf("create gitlab account: %d %s", acct.Code, acct.Body.String())
	}
	repo := register(t, f)

	r1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/7", "", "")
	var d1 gitservice.PrDetail
	if r1.Code != 200 || json.Unmarshal(r1.Body.Bytes(), &d1) != nil {
		t.Fatalf("GET GitLab PR failed: code=%d body=%s", r1.Code, r1.Body.String())
	}
	if len(d1.Reviewers) != 2 {
		t.Fatalf("expected approved + pending reviewer (2), got %+v", d1.Reviewers)
	}
	if d1.Reviewers[0].Name != "Bob Approver" || !d1.Reviewers[0].Approved {
		t.Fatalf("expected approved Bob first, got %+v", d1.Reviewers[0])
	}
	if d1.Reviewers[1].Name != "Carol Pending" || d1.Reviewers[1].Approved {
		t.Fatalf("expected pending Carol second, got %+v", d1.Reviewers[1])
	}

	// Second read reuses ProviderPageCache (no extra MR fetch)
	r2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/7", "", "")
	if r2.Code != 200 || mrFetches.Load() != 1 {
		t.Fatalf("expected cached read (fetches=1), got code=%d fetches=%d", r2.Code, mrFetches.Load())
	}

	// Foreground ?fresh=true invalidates cache and refreshes pending reviewers
	phase.Store(1)
	r3 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/7?fresh=true", "", "")
	var d3 gitservice.PrDetail
	if r3.Code != 200 || json.Unmarshal(r3.Body.Bytes(), &d3) != nil {
		t.Fatalf("fresh GET GitLab PR failed: code=%d body=%s", r3.Code, r3.Body.String())
	}
	if mrFetches.Load() != 2 || len(d3.Reviewers) != 2 || d3.Reviewers[1].Name != "Dave Fresh" || d3.Reviewers[1].Approved {
		t.Fatalf("expected refreshed pending Dave, fetches=%d reviewers=%+v", mrFetches.Load(), d3.Reviewers)
	}
}
