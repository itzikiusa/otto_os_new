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

func TestGitHubInlineCommentReactionTypedClassificationOwnerAndPRChecks(t *testing.T) {
	f := fixtureHTTP(t)
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /user":
			io.WriteString(w, `{"id":101,"login":"alice"}`)
		case "GET /repos/acme/project/pulls/comments/601":
			io.WriteString(w, `{"id":601,"pull_request_url":"https://api.github.invalid/repos/acme/project/pulls/12"}`)
		case "GET /repos/acme/project/pulls/comments/999":
			io.WriteString(w, `{"id":999,"pull_request_url":"https://api.github.invalid/repos/acme/project/pulls/99"}`)
		case "GET /repos/acme/project/issues/comments/999":
			w.WriteHeader(404)
		case "POST /repos/acme/project/pulls/comments/601/reactions":
			posts.Add(1)
			io.WriteString(w, `{"id":88,"content":"rocket","user":{"id":101,"login":"alice"}}`)
		case "GET /repos/acme/project/pulls/comments/601/reactions":
			io.WriteString(w, `[{"id":88,"content":"rocket","user":{"id":101,"login":"alice"}}]`)
		default:
			t.Errorf("unexpected GH inline reaction request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"tok-153"}`, "")
	repo := register(t, f)

	if deny := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/comments/601/reactions/rocket", "", "other"); deny.Code != 403 || posts.Load() != 0 {
		t.Fatalf("non-owner inline reaction must 403: code=%d posts=%d", deny.Code, posts.Load())
	}
	if rev := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/comments/review-7/reactions/rocket", "", ""); rev.Code != http.StatusBadRequest || posts.Load() != 0 {
		t.Fatalf("review summary reaction must 400: code=%d posts=%d", rev.Code, posts.Load())
	}
	if crossPR := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/comments/999/reactions/rocket", "", ""); crossPR.Code != 404 || posts.Load() != 0 {
		t.Fatalf("comment belonging to another PR must 404: code=%d posts=%d", crossPR.Code, posts.Load())
	}
	rPut := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/comments/601/reactions/rocket", "", "")
	var list []gitservice.PrReaction
	if rPut.Code != 200 || json.Unmarshal(rPut.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].Key != "rocket" || !list[0].Me || posts.Load() != 1 {
		t.Fatalf("inline PUT reaction failed: code=%d posts=%d list=%+v", rPut.Code, posts.Load(), list)
	}
}
