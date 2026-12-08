package githttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"testing"
)

func TestPRDetailOwnCommentCanEditAfterRefresh(t *testing.T) {
	cache := gitservice.NewProviderPageCache()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"id":7,"login":"Alice"}`))
		case "/repos/acme/project/pulls/12":
			_, _ = w.Write([]byte(`{"number":12,"title":"Own edit PR","body":"d","state":"open","draft":false,"user":{"login":"alice"},"head":{"ref":"feat/e","sha":"aaaa1111"},"base":{"ref":"main"},"updated_at":"2026-10-02T10:00:00Z","html_url":"https://github.com/acme/project/pull/12","labels":[]}`))
		case "/repos/acme/project/issues/12/comments":
			_, _ = w.Write([]byte(`[{"id":201,"user":{"id":7,"login":"alice"},"body":"mine","created_at":"2026-10-02T10:00:00Z"},{"id":202,"user":{"id":9,"login":"bob"},"body":"bobs","created_at":"2026-10-02T10:01:00Z"}]`))
		case "/repos/acme/project/pulls/12/comments", "/repos/acme/project/pulls/12/reviews":
			_, _ = w.Write([]byte(`[]`))
		case "/repos/acme/project/commits/aaaa1111/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[]}`))
		case "/repos/acme/project/commits/aaaa1111/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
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
		`{"provider":"github","label":"Alice GH","username":"alice","token":"tok-ce"}`, ""); r.Code != 200 {
		t.Fatalf("create account: %d", r.Code)
	}
	repo := register(t, f)

	resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12?fresh=true", "", "")
	var detail gitservice.PrDetail
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &detail) != nil || len(detail.Comments) != 2 {
		t.Fatalf("GET pr detail: code=%d comments=%+v", resp.Code, detail.Comments)
	}
	if !detail.Comments[0].CanEdit || detail.Comments[1].CanEdit {
		t.Fatalf("can_edit mismatch (want true, false): %+v", detail.Comments)
	}
}
