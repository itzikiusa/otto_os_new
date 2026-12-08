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

func TestPRCommentReactionPutAndDeleteNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	var reacted atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /user":
			io.WriteString(w, `{"id":101,"login":"alice"}`)
		case "GET /repos/acme/project/pulls/comments/501":
			w.WriteHeader(404)
		case "GET /repos/acme/project/issues/comments/501":
			io.WriteString(w, `{"id":501,"issue_url":"https://api.github.invalid/repos/acme/project/issues/12"}`)
		case "POST /repos/acme/project/issues/comments/501/reactions":
			reacted.Store(true)
			io.WriteString(w, `{"id":77,"content":"+1","user":{"id":101,"login":"alice"}}`)
		case "DELETE /repos/acme/project/issues/comments/501/reactions/77":
			reacted.Store(false)
			w.WriteHeader(204)
		case "GET /repos/acme/project/issues/comments/501/reactions":
			if reacted.Load() {
				io.WriteString(w, `[{"id":77,"content":"+1","user":{"id":101,"login":"alice"}}]`)
				return
			}
			io.WriteString(w, `[]`)
		default:
			t.Errorf("unexpected GH reaction request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"tok-92"}`, "")
	repo := register(t, f)

	if bad := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/comments/501/reactions/unknown_emoji", "", ""); bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown reaction key, got %d %s", bad.Code, bad.Body.String())
	}
	rPut := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/comments/501/reactions/thumbs_up", "", "")
	var list []gitservice.PrReaction
	if rPut.Code != 200 || json.Unmarshal(rPut.Body.Bytes(), &list) != nil || len(list) != 1 || list[0].Key != "thumbs_up" || list[0].Count != 1 || !list[0].Me {
		t.Fatalf("PUT reaction mismatch: code=%d list=%+v body=%s", rPut.Code, list, rPut.Body.String())
	}
	rDel := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/comments/501/reactions/thumbs_up", "", "")
	if rDel.Code != 200 || json.Unmarshal(rDel.Body.Bytes(), &list) != nil || len(list) != 0 {
		t.Fatalf("DELETE reaction mismatch: code=%d list=%+v body=%s", rDel.Code, list, rDel.Body.String())
	}
}
