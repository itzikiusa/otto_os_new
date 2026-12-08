package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"testing"
)

func TestPRMergeMethodsAndDisabledReasonsGoRustParity(t *testing.T) {
	t.Run("github-merge-checks-and-methods", func(t *testing.T) {
		f := fixtureHTTP(t)
		var methods []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && r.URL.Path == "/user":
				io.WriteString(w, `{"id":1,"login":"alice"}`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/pulls/8":
				io.WriteString(w, `{"number":8,"title":"Blocked PR","state":"open","mergeable":false,"mergeable_state":"blocked","user":{"login":"alice"},"head":{"ref":"f","sha":"head8"},"base":{"ref":"main"}}`)
			case r.Method == "PUT" && r.URL.Path == "/repos/acme/app/pulls/8/merge":
				var payload map[string]any
				_ = json.NewDecoder(r.Body).Decode(&payload)
				methods = append(methods, payload["merge_method"].(string))
				io.WriteString(w, `{"merged":true}`)
			case r.URL.Path == "/repos/acme/app/issues/8/comments", r.URL.Path == "/repos/acme/app/pulls/8/comments", r.URL.Path == "/repos/acme/app/pulls/8/reviews":
				io.WriteString(w, `[]`)
			case r.Method == "POST" && r.URL.Path == "/graphql":
				io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`)
			case r.URL.Path == "/repos/acme/app/commits/head8/check-runs":
				io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
			case r.URL.Path == "/repos/acme/app/commits/head8/status":
				io.WriteString(w, `{"state":"pending","statuses":[]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/app.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"t"}`, "")
		repo := register(t, f)

		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/8", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET PR 8 failed: %d %s", resp.Code, resp.Body.String())
		}
		if len(d.MergeChecks) != 2 || d.MergeChecks[0].Key != "conflicts" || d.MergeChecks[0].Passed || d.MergeChecks[1].Key != "branch_protection" || d.MergeChecks[1].Passed {
			t.Fatalf("expected Rust-parity merge_checks [conflicts, branch_protection], got %+v", d.MergeChecks)
		}
		for _, strat := range []string{"merge", "squash", "rebase"} {
			mr := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/8/merge", `{"strategy":"`+strat+`","expected_head_sha":"head8"}`, "")
			if mr.Code != 204 {
				t.Fatalf("merge strategy %s failed: %d %s", strat, mr.Code, mr.Body.String())
			}
		}
		if bad := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/8/merge", `{"strategy":"bogus"}`, ""); bad.Code != 422 {
			t.Fatalf("invalid strategy expected 422, got %d", bad.Code)
		}
		if len(methods) != 3 || methods[0] != "merge" || methods[1] != "squash" || methods[2] != "rebase" {
			t.Fatalf("unexpected forwarded merge methods: %+v", methods)
		}
	})

	t.Run("gitlab-merge-checks", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.EscapedPath() {
			case "/api/v4/projects/acme%2Fapp/merge_requests/9":
				io.WriteString(w, `{"iid":9,"title":"Blocked MR","state":"opened","detailed_merge_status":"not_approved","blocking_discussions_resolved":false,"source_branch":"f","target_branch":"main"}`)
			case "/api/v4/projects/acme%2Fapp/merge_requests/9/discussions", "/api/v4/projects/acme%2Fapp/merge_requests/9/pipelines":
				io.WriteString(w, `[]`)
			case "/api/v4/projects/acme%2Fapp/merge_requests/9/approvals":
				io.WriteString(w, `{"approved_by":[]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		glBase := server.URL
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGitlab(token, &glBase, gitservice.ProviderHTTPOptions{Client: server.Client(), Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/app.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"gitlab","label":"GL","username":"alice","token":"t"}`, "")
		repo := register(t, f)

		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/9", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET MR 9 failed: %d %s", resp.Code, resp.Body.String())
		}
		if len(d.MergeChecks) != 2 || d.MergeChecks[0].Key != "discussions" || d.MergeChecks[0].Passed || d.MergeChecks[1].Key != "approvals" || d.MergeChecks[1].Passed {
			t.Fatalf("expected Rust-parity GitLab merge_checks [discussions, approvals], got %+v", d.MergeChecks)
		}
	})
}
