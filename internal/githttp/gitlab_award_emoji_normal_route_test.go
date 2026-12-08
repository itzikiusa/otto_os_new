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

func TestGitLabAwardEmojiPermittedVocabularySingleMutationNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	var postCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v4/user":
			io.WriteString(w, `{"id":42,"username":"alice"}`)
		case "GET /api/v4/projects/acme%2Fglapp/merge_requests/9/discussions/deadbeef1234":
			io.WriteString(w, `{"id":"deadbeef1234","notes":[{"id":701,"system":false}]}`)
		case "POST /api/v4/projects/acme%2Fglapp/merge_requests/9/notes/701/award_emoji":
			postCount.Add(1)
			io.WriteString(w, `{"id":55,"name":"tada","user":{"id":42}}`)
		case "GET /api/v4/projects/acme%2Fglapp/merge_requests/9/notes/701/award_emoji":
			io.WriteString(w, `[{"id":55,"name":"tada","user":{"id":42}}]`)
		default:
			t.Errorf("unexpected GitLab award request: %s %s", r.Method, r.URL.EscapedPath())
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	baseURL := server.URL
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGitlab(token, &baseURL, gitservice.ProviderHTTPOptions{Client: server.Client(), Cache: gitservice.NewProviderPageCache()}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/glapp.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"gitlab","label":"GL","username":"alice","token":"tok-152"}`, "")
	repo := register(t, f)

	if deny := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/9/comments/deadbeef1234/reactions/hooray", "", "other"); deny.Code != 403 || postCount.Load() != 0 {
		t.Fatalf("non-owner must 403 with 0 mutations: code=%d posts=%d", deny.Code, postCount.Load())
	}
	if bad := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/9/comments/deadbeef1234/reactions/not_valid", "", ""); bad.Code != http.StatusBadRequest || postCount.Load() != 0 {
		t.Fatalf("invalid vocabulary must 400 with 0 mutations: code=%d posts=%d", bad.Code, postCount.Load())
	}
	rPut := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/9/comments/deadbeef1234/reactions/hooray", "", "")
	var list []gitservice.PrReaction
	if rPut.Code != 200 || json.Unmarshal(rPut.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].Key != "hooray" || list[0].Count != 1 || !list[0].Me || postCount.Load() != 1 {
		t.Fatalf("GitLab single mutation failed: code=%d posts=%d list=%+v body=%s", rPut.Code, postCount.Load(), list, rPut.Body.String())
	}
}
