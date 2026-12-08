package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"testing"
)

func TestPRSummaryAuthorIsMineAndReviewerAsksMeParity(t *testing.T) {
	f := fixtureHTTP(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			io.WriteString(w, `{"id":101,"login":"alice"}`)
		case "/repos/acme/project/pulls":
			io.WriteString(w, `[`+
				`{"number":1,"title":"Authored by me","state":"open","user":{"id":101,"login":"alice"},"head":{"ref":"f1","sha":"s1"},"base":{"ref":"main"},"requested_reviewers":[{"id":202,"login":"bob"}]},`+
				`{"number":2,"title":"Needs my review","state":"open","user":{"id":202,"login":"bob"},"head":{"ref":"f2","sha":"s2"},"base":{"ref":"main"},"requested_reviewers":[{"id":101,"login":"alice"}]}]`)
		case "/repos/acme/project/pulls/2":
			io.WriteString(w, `{"number":2,"title":"Needs my review","state":"open","user":{"id":202,"login":"bob"},"head":{"ref":"f2","sha":"s2"},"base":{"ref":"main"},"requested_reviewers":[{"id":101,"login":"alice"}]}`)
		case "/repos/acme/project/issues/2/comments", "/repos/acme/project/pulls/2/comments", "/repos/acme/project/pulls/2/reviews":
			io.WriteString(w, `[]`)
		case "/graphql":
			io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`)
		case "/repos/acme/project/commits/s2/check-runs":
			io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
		case "/repos/acme/project/commits/s2/status":
			io.WriteString(w, `{"state":"pending","statuses":[]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"tok-79"}`, "")
	repo := register(t, f)

	listResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
	var page gitservice.PrListResponse
	if listResp.Code != 200 || json.Unmarshal(listResp.Body.Bytes(), &page) != nil || len(page.Items) != 2 {
		t.Fatalf("PR list failed: %d %s", listResp.Code, listResp.Body.String())
	}
	if !page.Items[0].IsMine || page.Items[0].AsksMe {
		t.Fatalf("PR #1 expected is_mine=true asks_me=false, got %+v", page.Items[0])
	}
	if page.Items[1].IsMine || !page.Items[1].AsksMe {
		t.Fatalf("PR #2 expected is_mine=false asks_me=true, got %+v", page.Items[1])
	}

	detResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/2", "", "")
	var det gitservice.PrDetail
	if detResp.Code != 200 || json.Unmarshal(detResp.Body.Bytes(), &det) != nil || det.IsMine || !det.AsksMe {
		t.Fatalf("PR #2 detail expected is_mine=false asks_me=true, got %+v", det)
	}
}
