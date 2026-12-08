package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"strings"
	"testing"
)

func TestBitbucketPRStateVocabularyListAndDetail(t *testing.T) {
	f := fixtureHTTP(t)
	cache := gitservice.NewProviderPageCache()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2.0/user":
			io.WriteString(w, `{"uuid":"{alice-uuid}","account_id":"acct-alice"}`)
		case "/2.0/repositories/acme/project/pullrequests":
			if !strings.Contains(r.URL.RawQuery, "fields=%2Bvalues.participants") {
				t.Errorf("Bitbucket list missing participants partial-response field: %s", r.URL.RawQuery)
			}
			states := r.URL.Query()["state"]
			if len(states) == 2 && states[0] == "DECLINED" && states[1] == "SUPERSEDED" {
				io.WriteString(w, `{"values":[`+
					`{"id":3,"title":"Declined PR","state":"DECLINED","author":{"display_name":"Alice"},"source":{"branch":{"name":"d"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":false,"state":"changes_requested","user":{"display_name":"Bob"}}]},`+
					`{"id":4,"title":"Superseded PR","state":"SUPERSEDED","author":{"display_name":"Alice"},"source":{"branch":{"name":"s"}},"destination":{"branch":{"name":"main"}},"participants":[]}]}`)
				return
			}
			io.WriteString(w, `{"values":[`+
				`{"id":1,"title":"Open PR","state":"OPEN","author":{"display_name":"Alice"},"source":{"branch":{"name":"f1"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":false,"state":"changes_requested","user":{"display_name":"Bob"}},{"role":"PARTICIPANT","approved":false,"state":null,"user":{"display_name":"Commenter"}}]},`+
				`{"id":2,"title":"Merged PR","state":"MERGED","author":{"display_name":"Alice"},"source":{"branch":{"name":"f2"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":true,"state":"approved","user":{"display_name":"Carol"}}]}]}`)
		case "/2.0/repositories/acme/project/pullrequests/1":
			io.WriteString(w, `{"id":1,"title":"Open PR","state":"OPEN","description":"Body","author":{"display_name":"Alice"},"source":{"branch":{"name":"f1"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":false,"state":"changes_requested","user":{"display_name":"Bob"}},{"role":"PARTICIPANT","approved":false,"state":null,"user":{"display_name":"Commenter"}}]}`)
		case "/2.0/repositories/acme/project/pullrequests/1/comments":
			io.WriteString(w, `{"values":[]}`)
		case "/2.0/repositories/acme/project/pullrequests/1/statuses":
			io.WriteString(w, `{"values":[]}`)
		case "/2.0/repositories/acme/project/pullrequests/4":
			io.WriteString(w, `{"id":4,"title":"Superseded PR","state":"SUPERSEDED","description":"Old","author":{"display_name":"Alice"},"source":{"branch":{"name":"s"}},"destination":{"branch":{"name":"main"}},"participants":[]}`)
		case "/2.0/repositories/acme/project/pullrequests/4/comments":
			io.WriteString(w, `{"values":[]}`)
		case "/2.0/repositories/acme/project/pullrequests/4/statuses":
			io.WriteString(w, `{"values":[]}`)
		case "/2.0/repositories/acme/project/branch-restrictions",
			"/2.0/repositories/acme/project/pullrequests/1/tasks",
			"/2.0/repositories/acme/project/pullrequests/4/tasks":
			w.WriteHeader(404)
		default:
			t.Errorf("unexpected bitbucket path: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{
			Client: &http.Client{Transport: providerTransport{server.URL}},
			Cache:  cache,
		}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/acme/project.git")
	if acct := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"bitbucket","label":"Alice BB","username":"alice","token":"tok-bb-28"}`, ""); acct.Code != 200 {
		t.Fatalf("create bitbucket account: %d %s", acct.Code, acct.Body.String())
	}
	repo := register(t, f)

	// Declined filter normalizes both DECLINED and SUPERSEDED to canonical "declined"
	decl := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=declined", "", "")
	var declPage gitservice.PrListResponse
	if decl.Code != 200 || json.Unmarshal(decl.Body.Bytes(), &declPage) != nil || len(declPage.Items) != 2 {
		t.Fatalf("declined list failed: code=%d body=%s", decl.Code, decl.Body.String())
	}
	if declPage.Items[0].State != "declined" || declPage.Items[1].State != "declined" {
		t.Fatalf("expected canonical declined state for DECLINED/SUPERSEDED, got %+v", declPage.Items)
	}
	if declPage.Items[0].Review == nil || declPage.Items[0].Review.Status != "changes_requested" {
		t.Fatalf("expected changes_requested review summary in list, got %+v", declPage.Items[0].Review)
	}

	// All list reports canonical states and review summary verdicts
	allResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=all", "", "")
	var allPage gitservice.PrListResponse
	if allResp.Code != 200 || json.Unmarshal(allResp.Body.Bytes(), &allPage) != nil || len(allPage.Items) != 2 {
		t.Fatalf("all list failed: code=%d body=%s", allResp.Code, allResp.Body.String())
	}
	if allPage.Items[0].State != "open" || allPage.Items[0].Review == nil || allPage.Items[0].Review.Status != "changes_requested" {
		t.Fatalf("unexpected open item state/review: %+v", allPage.Items[0])
	}
	if allPage.Items[1].State != "merged" || allPage.Items[1].Review == nil || allPage.Items[1].Review.Status != "approved" || allPage.Items[1].Review.Approvals != 1 {
		t.Fatalf("unexpected merged item state/review: %+v", allPage.Items[1])
	}

	// Detail matches list vocabulary: SUPERSEDED -> "declined"; OPEN excludes plain commenter & marks changes_requested
	d4Resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/4", "", "")
	var d4 gitservice.PrDetail
	if d4Resp.Code != 200 || json.Unmarshal(d4Resp.Body.Bytes(), &d4) != nil || d4.State != "declined" {
		t.Fatalf("expected SUPERSEDED detail state=declined, got code=%d detail=%+v", d4Resp.Code, d4)
	}
	d1Resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/1", "", "")
	var d1 gitservice.PrDetail
	if d1Resp.Code != 200 || json.Unmarshal(d1Resp.Body.Bytes(), &d1) != nil {
		t.Fatalf("detail 1 failed: code=%d body=%s", d1Resp.Code, d1Resp.Body.String())
	}
	if d1.State != "open" || len(d1.Reviewers) != 1 || d1.Reviewers[0].Name != "Bob" || !d1.Reviewers[0].ChangesRequested || d1.Reviewers[0].Approved {
		t.Fatalf("expected filtered reviewer Bob with changes_requested=true, got %+v", d1.Reviewers)
	}
}
