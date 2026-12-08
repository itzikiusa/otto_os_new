package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"testing"
)

func TestPRSummaryCreatedAtAndReviewerIsMeParity(t *testing.T) {
	f := fixtureHTTP(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			io.WriteString(w, `{"id":101,"login":"alice"}`)
		case "/repos/acme/project/pulls":
			io.WriteString(w, `[{"number":12,"title":"CreatedAt PR","state":"open","user":{"login":"bob"},"head":{"ref":"f","sha":"s1"},"base":{"ref":"main"},"created_at":"2026-12-01T09:00:00Z","updated_at":"2026-12-06T10:00:00Z"}]`)
		case "/repos/acme/project/pulls/12":
			io.WriteString(w, `{"number":12,"title":"CreatedAt PR","state":"open","user":{"login":"bob"},"head":{"ref":"f","sha":"s1"},"base":{"ref":"main"},"created_at":"2026-12-01T09:00:00Z","updated_at":"2026-12-06T10:00:00Z","requested_reviewers":[{"id":202,"login":"carol"}]}`)
		case "/repos/acme/project/issues/12/comments", "/repos/acme/project/pulls/12/comments":
			io.WriteString(w, `[]`)
		case "/repos/acme/project/pulls/12/reviews":
			io.WriteString(w, `[{"user":{"id":101,"login":"alice"},"state":"APPROVED","submitted_at":"2026-12-06T10:01:00Z"}]`)
		case "/graphql":
			io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`)
		case "/repos/acme/project/commits/s1/check-runs":
			io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
		case "/repos/acme/project/commits/s1/status":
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
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"tok-68"}`, "")
	repo := register(t, f)

	listResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
	var page gitservice.PrListResponse
	if listResp.Code != 200 || json.Unmarshal(listResp.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].CreatedAt == nil {
		t.Fatalf("expected created_at on PR list item, got code=%d page=%+v", listResp.Code, page)
	}

	detResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	var det gitservice.PrDetail
	if detResp.Code != 200 || json.Unmarshal(detResp.Body.Bytes(), &det) != nil || det.CreatedAt == nil {
		t.Fatalf("expected created_at on PR detail, got code=%d detail=%+v", detResp.Code, det)
	}
	if len(det.Reviewers) != 2 || !det.Reviewers[0].IsMe || det.Reviewers[1].IsMe {
		t.Fatalf("expected alice is_me=true and carol is_me=false, got %+v", det.Reviewers)
	}
}
