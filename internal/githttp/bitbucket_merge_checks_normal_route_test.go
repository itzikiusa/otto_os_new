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

func TestBitbucketMergeChecksBranchRestrictionsAndTasksNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	var ruleFetches atomic.Int32
	cache := gitservice.NewProviderPageCache()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2.0/user":
			io.WriteString(w, `{"uuid":"{u1}"}`)
		case "/2.0/repositories/acme/bbapp/branch-restrictions":
			ruleFetches.Add(1)
			io.WriteString(w, `{"values":[`+
				`{"kind":"require_approvals_to_merge","pattern":"release/*","value":2},`+
				`{"kind":"require_no_changes_requested","pattern":"release/*"},`+
				`{"kind":"require_tasks_to_be_completed","pattern":"release/*"},`+
				`{"kind":"require_passing_builds_to_merge","pattern":"release/*","value":1}]}`)
		case "/2.0/repositories/acme/bbapp/pullrequests/10":
			io.WriteString(w, `{"id":10,"title":"Release PR","state":"OPEN","description":"b","author":{"uuid":"{u1}","display_name":"Alice"},"source":{"branch":{"name":"feat"}},"destination":{"branch":{"name":"release/1.2"}},"participants":[{"role":"REVIEWER","approved":true,"state":"approved","user":{"display_name":"Bob"}},{"role":"REVIEWER","approved":false,"state":"changes_requested","user":{"display_name":"Carol"}}]}`)
		case "/2.0/repositories/acme/bbapp/pullrequests/10/comments":
			io.WriteString(w, `{"values":[]}`)
		case "/2.0/repositories/acme/bbapp/pullrequests/10/tasks":
			io.WriteString(w, `{"values":[{"state":"UNRESOLVED"},{"state":"RESOLVED"}]}`)
		case "/2.0/repositories/acme/bbapp/pullrequests/10/statuses":
			io.WriteString(w, `{"values":[{"state":"SUCCESSFUL"}]}`)
		default:
			t.Errorf("unexpected BB checks path: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: cache}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/acme/bbapp.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"bitbucket","label":"BB","username":"alice","token":"tok-187"}`, "")
	repo := register(t, f)

	resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/10", "", "")
	var d gitservice.PrDetail
	if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
		t.Fatalf("GET BB PR failed: %d %s", resp.Code, resp.Body.String())
	}
	if len(d.MergeChecks) != 4 {
		t.Fatalf("expected 4 Bitbucket merge checks, got %+v", d.MergeChecks)
	}
	if d.MergeChecks[0].Key != "approvals" || d.MergeChecks[0].Passed {
		t.Fatalf("expected approvals 1 of 2 failing: %+v", d.MergeChecks[0])
	}
	if d.MergeChecks[1].Key != "no_changes_requested" || d.MergeChecks[1].Passed {
		t.Fatalf("expected no_changes_requested failing: %+v", d.MergeChecks[1])
	}
	if d.MergeChecks[2].Key != "tasks" || d.MergeChecks[2].Passed {
		t.Fatalf("expected tasks 1 open failing: %+v", d.MergeChecks[2])
	}
	if d.MergeChecks[3].Key != "builds" || !d.MergeChecks[3].Passed {
		t.Fatalf("expected builds 1 of 1 passing: %+v", d.MergeChecks[3])
	}
	if ruleFetches.Load() != 1 {
		t.Fatalf("expected 1 memoized branch-restrictions read, got %d", ruleFetches.Load())
	}
}
