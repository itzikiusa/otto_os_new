package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPRReviewThreadResolveNormalRoute(t *testing.T) {
	var mutateCalls atomic.Int32
	var resolved atomic.Bool
	cache := gitservice.NewProviderPageCache()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"id":7,"login":"alice"}`))
		case "/repos/acme/project/pulls/12":
			_, _ = w.Write([]byte(`{"number":12,"title":"Thread PR","body":"d","state":"open","draft":false,"user":{"login":"alice"},"head":{"ref":"feat/t","sha":"aaaa1111"},"base":{"ref":"main"},"updated_at":"2026-10-02T10:00:00Z","html_url":"https://github.com/acme/project/pull/12","labels":[]}`))
		case "/repos/acme/project/issues/12/comments", "/repos/acme/project/pulls/12/reviews":
			_, _ = w.Write([]byte(`[]`))
		case "/repos/acme/project/pulls/12/comments":
			_, _ = w.Write([]byte(`[{"id":101,"path":"a.go","line":5,"side":"RIGHT","user":{"id":7,"login":"alice"},"body":"check","created_at":"2026-10-02T10:00:00Z"}]`))
		case "/repos/acme/project/commits/aaaa1111/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[]}`))
		case "/repos/acme/project/commits/aaaa1111/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case "/graphql":
			var body struct {
				Query string `json:"query"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if strings.Contains(body.Query, "resolveReviewThread") {
				mutateCalls.Add(1)
				resolved.Store(true)
				_, _ = w.Write([]byte(`{"data":{"resolveReviewThread":{"thread":{"id":"PRRT_1"}}}}`))
				return
			}
			if strings.Contains(body.Query, "unresolveReviewThread") {
				mutateCalls.Add(1)
				resolved.Store(false)
				_, _ = w.Write([]byte(`{"data":{"unresolveReviewThread":{"thread":{"id":"PRRT_1"}}}}`))
				return
			}
			state := "false"
			if resolved.Load() {
				state = "true"
			}
			_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"PRRT_1","isResolved":` + state + `,"comments":{"nodes":[{"databaseId":101}]}}]}}}}}`))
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
		`{"provider":"github","label":"Alice GH","username":"alice","token":"tok-res"}`, ""); r.Code != 200 {
		t.Fatalf("create account: %d", r.Code)
	}
	repo := register(t, f)

	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if denied := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/12/comments/PRRT_1/resolve", `{"resolved":true}`, "other"); denied.Code != 403 || mutateCalls.Load() != 0 {
		t.Fatalf("viewer resolve expected 403: code=%d calls=%d", denied.Code, mutateCalls.Load())
	}

	if res := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/12/comments/PRRT_1/resolve", `{"resolved":true}`, ""); res.Code != 204 || mutateCalls.Load() != 1 {
		t.Fatalf("resolve thread: code=%d calls=%d body=%s", res.Code, mutateCalls.Load(), res.Body.String())
	}
	d1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	var detail gitservice.PrDetail
	if d1.Code != 200 || json.Unmarshal(d1.Body.Bytes(), &detail) != nil || len(detail.Comments) != 1 || !detail.Comments[0].Resolved {
		t.Fatalf("expected resolved=true after resolve: %+v", detail.Comments)
	}
	if reopen := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/12/comments/PRRT_1/resolve", `{"resolved":false}`, ""); reopen.Code != 204 || mutateCalls.Load() != 2 {
		t.Fatalf("reopen thread: code=%d calls=%d", reopen.Code, mutateCalls.Load())
	}
}
