package githttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"sync/atomic"
	"testing"
)

// TestRepoPRApproveAndWithdrawNormalRoute verifies POST/DELETE .../approve and
// POST/DELETE .../request-changes over the shared Go/Wails provider transport.
func TestRepoPRApproveAndWithdrawNormalRoute(t *testing.T) {
	var postReviews, dismissCalls atomic.Int32
	var reviewState atomic.Value
	reviewState.Store("APPROVED")
	cache := gitservice.NewProviderPageCache()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-review-tok" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"id":7,"login":"alice"}`))
		case r.Method == "POST" && r.URL.Path == "/repos/acme/project/pulls/12/reviews":
			postReviews.Add(1)
			_, _ = w.Write([]byte(`{"id":501}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/12/reviews":
			st := reviewState.Load().(string)
			_, _ = w.Write([]byte(`[{"id":400,"user":{"id":2,"login":"bob"},"state":"APPROVED"},{"id":501,"user":{"id":7,"login":"alice"},"state":"` + st + `"}]`))
		case r.Method == "PUT" && r.URL.Path == "/repos/acme/project/pulls/12/reviews/501/dismissals":
			dismissCalls.Add(1)
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"id":501,"state":"DISMISSED"}`))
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
		`{"provider":"github","label":"Alice GH","username":"alice","token":"fixture-review-tok"}`, ""); r.Code != 200 {
		t.Fatalf("create account: %d %s", r.Code, r.Body.String())
	}
	repo := register(t, f)

	// Viewer & foreign-owner Editor denied 403.
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if got := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/approve", "", "other"); got.Code != 403 || dismissCalls.Load() != 0 {
		t.Fatalf("foreign owner DELETE /approve expected 403: code=%d dismiss=%d", got.Code, dismissCalls.Load())
	}

	// Owner approve + withdraw approval (204).
	if got := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/12/approve", "", ""); got.Code != 204 || postReviews.Load() != 1 {
		t.Fatalf("approve: code=%d posts=%d", got.Code, postReviews.Load())
	}
	if got := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/approve", "", ""); got.Code != 204 || dismissCalls.Load() != 1 {
		t.Fatalf("unapprove: code=%d dismiss=%d body=%s", got.Code, dismissCalls.Load(), got.Body.String())
	}

	// Owner request-changes + withdraw change request (204), then 409 when already DISMISSED.
	reviewState.Store("CHANGES_REQUESTED")
	if got := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/12/request-changes", `{"body":"needs fix"}`, ""); got.Code != 204 || postReviews.Load() != 2 {
		t.Fatalf("request-changes: code=%d posts=%d", got.Code, postReviews.Load())
	}
	if got := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/request-changes", "", ""); got.Code != 204 || dismissCalls.Load() != 2 {
		t.Fatalf("withdraw request-changes: code=%d dismiss=%d body=%s", got.Code, dismissCalls.Load(), got.Body.String())
	}
	reviewState.Store("DISMISSED")
	if got := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/approve", "", ""); got.Code != 409 {
		t.Fatalf("withdraw with no active approval expected 409: code=%d body=%s", got.Code, got.Body.String())
	}
}
