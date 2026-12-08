package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"testing"
)

func TestProviderUserIdentityFailurePreservesSafeAttributionWithoutCrossOwnerEdit(t *testing.T) {
	t.Run("gitlab_user_500", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.EscapedPath() {
			case "/api/v4/user":
				w.WriteHeader(500)
				io.WriteString(w, `{"message":"user lookup unavailable"}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/5":
				io.WriteString(w, `{"iid":5,"title":"GL Fallback","state":"opened","description":"body","author":{"id":42,"name":"Alice"},"source_branch":"f","target_branch":"main","web_url":"https://gitlab.invalid/5","sha":"s1","reviewers":[{"id":42,"name":"Alice"}]}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/5/discussions":
				io.WriteString(w, `[{"id":"d1","notes":[{"id":11,"body":"hi","author":{"id":42,"name":"Alice"}}]}]`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/5/approvals":
				io.WriteString(w, `{"approved_by":[]}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/5/pipelines":
				io.WriteString(w, `[]`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		baseURL := server.URL
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGitlab(token, &baseURL, gitservice.ProviderHTTPOptions{Client: server.Client(), Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/glapp.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"gitlab","label":"GL","username":"alice","token":"tok-154-gl"}`, "")
		repo := register(t, f)
		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/5", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("expected 200 despite /user 500: code=%d body=%s", resp.Code, resp.Body.String())
		}
		if d.IsMine || d.AsksMe || (len(d.Reviewers) > 0 && d.Reviewers[0].IsMe) || (len(d.Comments) > 0 && d.Comments[0].CanEdit) {
			t.Fatalf("identity failure must not admit is_mine/asks_me/is_me/can_edit: %+v", d)
		}
	})

	t.Run("bitbucket_user_500", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/2.0/user":
				w.WriteHeader(500)
			case "/2.0/repositories/acme/bbapp/pullrequests/6":
				io.WriteString(w, `{"id":6,"title":"BB Fallback","state":"OPEN","description":"body","author":{"uuid":"{u1}","display_name":"Alice"},"source":{"branch":{"name":"f"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":false,"user":{"uuid":"{u1}","display_name":"Alice"}}]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/6/comments":
				io.WriteString(w, `{"values":[{"id":21,"content":{"raw":"hi"},"user":{"uuid":"{u1}","display_name":"Alice"}}]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/6/statuses":
				io.WriteString(w, `{"values":[]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/acme/bbapp.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"bitbucket","label":"BB","username":"alice","token":"tok-154-bb"}`, "")
		repo := register(t, f)
		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/6", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("expected 200 despite /2.0/user 500: code=%d body=%s", resp.Code, resp.Body.String())
		}
		if d.IsMine || d.AsksMe || (len(d.Reviewers) > 0 && d.Reviewers[0].IsMe) || (len(d.Comments) > 0 && d.Comments[0].CanEdit) {
			t.Fatalf("BB identity failure must not admit edit/attribution: %+v", d)
		}
	})
}
