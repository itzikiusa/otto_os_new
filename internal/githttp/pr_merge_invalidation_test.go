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

func TestPRMergeRefreshesListDetailAndGraphSingleInvalidation(t *testing.T) {
	f := fixtureHTTP(t)
	var merged atomic.Bool
	var listFetches atomic.Int32
	var detailFetches atomic.Int32
	cache := gitservice.NewProviderPageCache()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/user":
			io.WriteString(w, `{"id":1,"login":"alice"}`)
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls":
			listFetches.Add(1)
			if !merged.Load() {
				io.WriteString(w, `[{"number":12,"title":"Merge me","state":"open","user":{"login":"alice"},"head":{"ref":"feat","sha":"sha12"},"base":{"ref":"main"}}]`)
				return
			}
			io.WriteString(w, `[]`)
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/12":
			detailFetches.Add(1)
			if !merged.Load() {
				io.WriteString(w, `{"number":12,"title":"Merge me","state":"open","user":{"login":"alice"},"head":{"ref":"feat","sha":"sha12"},"base":{"ref":"main"}}`)
				return
			}
			io.WriteString(w, `{"number":12,"title":"Merge me","state":"closed","merged_at":"2026-12-06T11:00:00Z","user":{"login":"alice"},"head":{"ref":"feat","sha":"sha12"},"base":{"ref":"main"}}`)
		case r.Method == "PUT" && r.URL.Path == "/repos/acme/project/pulls/12/merge":
			merged.Store(true)
			io.WriteString(w, `{"merged":true}`)
		case r.URL.Path == "/repos/acme/project/issues/12/comments", r.URL.Path == "/repos/acme/project/pulls/12/comments", r.URL.Path == "/repos/acme/project/pulls/12/reviews":
			io.WriteString(w, `[]`)
		case r.Method == "POST" && r.URL.Path == "/graphql":
			io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`)
		case r.URL.Path == "/repos/acme/project/commits/sha12/check-runs":
			io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
		case r.URL.Path == "/repos/acme/project/commits/sha12/status":
			io.WriteString(w, `{"state":"pending","statuses":[]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: cache}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"tok-39"}`, "")
	repo := register(t, f)

	// Warm both PR list and PR detail caches
	l1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
	var page1 gitservice.PrListResponse
	if l1.Code != 200 || json.Unmarshal(l1.Body.Bytes(), &page1) != nil || len(page1.Items) != 1 {
		t.Fatalf("warm open list failed: code=%d page=%+v", l1.Code, page1)
	}
	d1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	var det1 gitservice.PrDetail
	if d1.Code != 200 || json.Unmarshal(d1.Body.Bytes(), &det1) != nil || det1.State != "open" {
		t.Fatalf("warm detail failed: code=%d det=%+v", d1.Code, det1)
	}
	// Cached repeats do not hit upstream
	_ = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
	if listFetches.Load() != 1 {
		t.Fatalf("expected 1 cached list fetch before merge, got %d", listFetches.Load())
	}

	// Merge triggers single repo-read invalidation so list + detail refresh without ?fresh=true
	mr := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/12/merge", `{"strategy":"squash","expected_head_sha":"sha12"}`, "")
	if mr.Code != 204 {
		t.Fatalf("merge failed: %d %s", mr.Code, mr.Body.String())
	}
	l2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
	var page2 gitservice.PrListResponse
	if l2.Code != 200 || json.Unmarshal(l2.Body.Bytes(), &page2) != nil || len(page2.Items) != 0 {
		t.Fatalf("post-merge open list still stale: code=%d page=%+v", l2.Code, page2)
	}
	d2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	var det2 gitservice.PrDetail
	if d2.Code != 200 || json.Unmarshal(d2.Body.Bytes(), &det2) != nil || det2.State != "merged" {
		t.Fatalf("post-merge detail still stale: code=%d det=%+v", d2.Code, det2)
	}
	// Subsequent reads hit fresh cache (no duplicate invalidation thrash)
	_ = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
	if listFetches.Load() != 2 {
		t.Fatalf("expected exact 2 list fetches (pre + post merge), got %d", listFetches.Load())
	}
	// Graph read remains healthy
	if logResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/log?limit=10", "", ""); logResp.Code != 200 {
		t.Fatalf("graph log after merge failed: %d", logResp.Code)
	}
}
