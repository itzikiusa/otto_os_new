package githttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"strings"
	"sync"
	"testing"
)

func TestFakeProviderAccountRotationUpdatesCanEditAndReactionMine(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		user := "alice"
		userID := "101"
		if strings.Contains(auth, "tok-bob") {
			user = "bob"
			userID = "202"
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/user":
			_, _ = w.Write([]byte(`{"id":` + userID + `,"login":"` + user + `"}`))
		case "/repos/org/demo/pulls/1":
			_, _ = w.Write([]byte(`{"number":1,"title":"Rot","body":"","state":"open","draft":false,"user":{"id":101,"login":"alice"},"head":{"ref":"feat","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"base":{"ref":"main"},"requested_reviewers":[],"html_url":"http://fake/pr/1","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
		case "/repos/org/demo/issues/1/comments":
			_, _ = w.Write([]byte(`[{"id":10,"user":{"id":101,"login":"alice"},"body":"alice note","reactions":{"+1":1},"created_at":"2026-01-01T00:00:00Z"},{"id":11,"user":{"id":202,"login":"bob"},"body":"bob note","created_at":"2026-01-01T00:00:00Z"}]`))
		case "/repos/org/demo/pulls/1/comments", "/repos/org/demo/pulls/1/reviews":
			_, _ = w.Write([]byte(`[]`))
		case "/repos/org/demo/issues/comments/10/reactions":
			_, _ = w.Write([]byte(`[{"id":1,"content":"+1","user":{"id":202,"login":"bob"}}]`))
		case "/repos/org/demo/issues/comments/11/reactions":
			_, _ = w.Write([]byte(`[]`))
		case "/repos/org/demo/commits/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[]}`))
		case "/repos/org/demo/commits/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)

	f := fixtureHTTP(t)
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
			Client: &http.Client{Transport: providerTransport{srv.URL}},
			Cache:  gitservice.NewProviderPageCache(),
		}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/org/demo.git")
	repo := register(t, f)

	createAcct := func(label, username, token string) gitservice.Account {
		body, _ := json.Marshal(map[string]any{"provider": "github", "label": label, "username": username, "token": token})
		res := request(t, f, "POST", "/api/v1/git/accounts", string(body), "")
		if res.Code != 200 {
			t.Fatalf("create acct=%d %s", res.Code, res.Body.String())
		}
		var a gitservice.Account
		if err := json.Unmarshal(res.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}

	acctA := createAcct("Alice", "alice", "tok-alice")
	acctB := createAcct("Bob", "bob", "tok-bob")

	bind := func(aid string) {
		body, _ := json.Marshal(map[string]any{"git_account_id": aid})
		if res := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID, string(body), ""); res.Code != 200 {
			t.Fatalf("bind=%d %s", res.Code, res.Body.String())
		}
	}

	bind(acctA.ID)
	resA := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/1", "", "")
	if resA.Code != 200 {
		t.Fatalf("pr A=%d %s", resA.Code, resA.Body.String())
	}
	var prA gitservice.PrDetail
	if err := json.Unmarshal(resA.Body.Bytes(), &prA); err != nil || len(prA.Comments) != 2 {
		t.Fatalf("prA=%+v err=%v", prA, err)
	}
	if !prA.Comments[0].CanEdit || prA.Comments[1].CanEdit {
		t.Fatalf("account A edit ownership wrong: %+v", prA.Comments)
	}
	if len(prA.Comments[0].Reactions) != 1 || prA.Comments[0].Reactions[0].Me {
		t.Fatalf("expected alice reaction me=false before rotation: %+v", prA.Comments[0].Reactions)
	}

	// Rotate repo to Account B and delete Account A -> ownership & reaction me flip cleanly.
	bind(acctB.ID)
	if del := request(t, f, "DELETE", "/api/v1/git/accounts/"+acctA.ID, "", ""); del.Code != 204 {
		t.Fatalf("delete acctA=%d %s", del.Code, del.Body.String())
	}
	resB := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/1?fresh=true", "", "")
	if resB.Code != 200 {
		t.Fatalf("pr B=%d %s", resB.Code, resB.Body.String())
	}
	var prB gitservice.PrDetail
	if err := json.Unmarshal(resB.Body.Bytes(), &prB); err != nil || len(prB.Comments) != 2 {
		t.Fatalf("prB=%+v err=%v", prB, err)
	}
	if prB.Comments[0].CanEdit || !prB.Comments[1].CanEdit {
		t.Fatalf("account B edit ownership wrong after rotation: %+v", prB.Comments)
	}
	if len(prB.Comments[0].Reactions) != 1 || !prB.Comments[0].Reactions[0].Me {
		t.Fatalf("expected bob reaction me=true after rotation: %+v", prB.Comments[0].Reactions)
	}
}

func TestBitbucketMultivalentRestrictionsMaxAndPartialDefaultReviewers(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/2.0/user":
			_, _ = w.Write([]byte(`{"uuid":"{me}","account_id":"acct-me","nickname":"me"}`))
		case "/2.0/repositories/ws/repo/pullrequests/5":
			_, _ = w.Write([]byte(`{"id":5,"title":"BB","description":"","state":"OPEN","author":{"uuid":"{me}","nickname":"me"},"source":{"branch":{"name":"feat"},"commit":{"hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},"destination":{"branch":{"name":"main"}},"participants":[{"user":{"uuid":"{def-1}","account_id":"acct-1","nickname":"rev1"},"approved":true,"state":"approved"}],"links":{"html":{"href":"http://fake/pr/5"}},"created_on":"2026-01-01T00:00:00Z","updated_on":"2026-01-01T00:00:00Z"}`))
		case "/2.0/repositories/ws/repo/branch-restrictions":
			// Intentionally reverse order + overlapping glob rules requiring 1 and 3 approvals.
			_, _ = w.Write([]byte(`{"values":[` +
				`{"kind":"require_default_reviewer_approvals_to_merge","branch_match_kind":"glob","pattern":"main","value":1},` +
				`{"kind":"require_approvals_to_merge","branch_match_kind":"glob","pattern":"*","value":1},` +
				`{"kind":"require_approvals_to_merge","branch_match_kind":"glob","pattern":"main","value":3}` +
				`]}`))
		case "/2.0/repositories/ws/repo/effective-default-reviewers":
			// Partial upstream entries: empty object, flat account_id-only, and valid wrapped user.
			_, _ = w.Write([]byte(`{"values":[{},{"account_id":"acct-only"},{"user":{"uuid":"{def-1}"}}]}`))
		case "/2.0/repositories/ws/repo/pullrequests/5/comments", "/2.0/repositories/ws/repo/pullrequests/5/statuses":
			_, _ = w.Write([]byte(`{"values":[]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)

	f := fixtureHTTP(t)
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{
			Client: &http.Client{Transport: providerTransport{srv.URL}},
			Cache:  gitservice.NewProviderPageCache(),
		}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/ws/repo.git")
	repo := register(t, f)
	body, _ := json.Marshal(map[string]any{"provider": "bitbucket", "label": "BB", "username": "me", "token": "bb-tok"})
	aRes := request(t, f, "POST", "/api/v1/git/accounts", string(body), "")
	if aRes.Code != 200 {
		t.Fatalf("create bb acct=%d %s", aRes.Code, aRes.Body.String())
	}
	var acct gitservice.Account
	if err := json.Unmarshal(aRes.Body.Bytes(), &acct); err != nil {
		t.Fatal(err)
	}
	bindBody, _ := json.Marshal(map[string]any{"git_account_id": acct.ID})
	if bRes := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID, string(bindBody), ""); bRes.Code != 200 {
		t.Fatalf("bind bb=%d %s", bRes.Code, bRes.Body.String())
	}

	res := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/5", "", "")
	if res.Code != 200 {
		t.Fatalf("bb pr=%d %s", res.Code, res.Body.String())
	}
	var pr gitservice.PrDetail
	if err := json.Unmarshal(res.Body.Bytes(), &pr); err != nil {
		t.Fatal(err)
	}
	if len(pr.MergeChecks) != 2 || pr.MergeChecks[0].Key != "approvals" || pr.MergeChecks[1].Key != "default_reviewer_approvals" {
		t.Fatalf("unexpected canonical check order: %+v", pr.MergeChecks)
	}
	if pr.MergeChecks[0].Passed || pr.MergeChecks[0].Detail == nil || *pr.MergeChecks[0].Detail != "1 of 3" {
		t.Fatalf("expected strictest multivalent threshold 1 of 3, got %+v", pr.MergeChecks[0])
	}
	if !pr.MergeChecks[1].Passed {
		t.Fatalf("expected default reviewer approval to pass with partial upstream entries: %+v", pr.MergeChecks[1])
	}
}

func TestOwnerEditorReactionRefreshPreservesCommentBodyAndSiblingCounts(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	hasThumbs := false
	const wantBody = "Keep exact markdown **body** untouched"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"id":101,"login":"alice"}`))
		case r.URL.Path == "/repos/org/demo/pulls/7":
			_, _ = w.Write([]byte(`{"number":7,"title":"React","body":"","state":"open","draft":false,"user":{"id":101,"login":"alice"},"head":{"ref":"feat","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"base":{"ref":"main"},"requested_reviewers":[],"html_url":"http://fake/pr/7","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`))
		case r.URL.Path == "/repos/org/demo/issues/7/comments":
			rollup := `{"rocket":2}`
			if hasThumbs {
				rollup = `{"rocket":2,"+1":1}`
			}
			_, _ = w.Write([]byte(`[{"id":77,"user":{"id":101,"login":"alice"},"body":"` + wantBody + `","reactions":` + rollup + `,"created_at":"2026-01-01T00:00:00Z"}]`))
		case r.URL.Path == "/repos/org/demo/pulls/comments/77" && r.Method == "GET":
			w.WriteHeader(404)
		case r.URL.Path == "/repos/org/demo/issues/comments/77" && r.Method == "GET":
			_, _ = w.Write([]byte(`{"id":77,"issue_url":"https://api.github.com/repos/org/demo/issues/7"}`))
		case r.URL.Path == "/repos/org/demo/issues/comments/77/reactions" && r.Method == "POST":
			hasThumbs = true
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":901,"content":"+1","user":{"id":101,"login":"alice"}}`))
		case r.URL.Path == "/repos/org/demo/issues/comments/77/reactions/901" && r.Method == "DELETE":
			hasThumbs = false
			w.WriteHeader(204)
		case r.URL.Path == "/repos/org/demo/issues/comments/77/reactions" && r.Method == "GET":
			rows := `[{"id":500,"content":"rocket","user":{"id":202,"login":"bob"}},{"id":501,"content":"rocket","user":{"id":303,"login":"carol"}}`
			if hasThumbs {
				rows += `,{"id":901,"content":"+1","user":{"id":101,"login":"alice"}}`
			}
			rows += `]`
			_, _ = w.Write([]byte(rows))
		case r.URL.Path == "/repos/org/demo/pulls/7/comments" || r.URL.Path == "/repos/org/demo/pulls/7/reviews":
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/repos/org/demo/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[]}`))
		case r.URL.Path == "/repos/org/demo/commits/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)

	f := fixtureHTTP(t)
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
			Client: &http.Client{Transport: providerTransport{srv.URL}},
			Cache:  gitservice.NewProviderPageCache(),
		}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/org/demo.git")
	repo := register(t, f)
	body, _ := json.Marshal(map[string]any{"provider": "github", "label": "GH", "username": "alice", "token": "gh-tok"})
	aRes := request(t, f, "POST", "/api/v1/git/accounts", string(body), "")
	if aRes.Code != 200 {
		t.Fatalf("create gh acct=%d %s", aRes.Code, aRes.Body.String())
	}
	var acct gitservice.Account
	if err := json.Unmarshal(aRes.Body.Bytes(), &acct); err != nil {
		t.Fatal(err)
	}
	bindBody, _ := json.Marshal(map[string]any{"git_account_id": acct.ID})
	if bRes := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID, string(bindBody), ""); bRes.Code != 200 {
		t.Fatalf("bind gh=%d %s", bRes.Code, bRes.Body.String())
	}

	// Add thumbs_up reaction and refresh PR.
	if put := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/7/comments/77/reactions/thumbs_up", "", ""); put.Code != 200 {
		t.Fatalf("PUT reaction=%d %s", put.Code, put.Body.String())
	}
	afterAdd := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/7?fresh=true", "", "")
	if afterAdd.Code != 200 {
		t.Fatalf("GET pr after add=%d %s", afterAdd.Code, afterAdd.Body.String())
	}
	var prAdd gitservice.PrDetail
	if err := json.Unmarshal(afterAdd.Body.Bytes(), &prAdd); err != nil {
		t.Fatal(err)
	}
	if len(prAdd.Comments) != 1 || prAdd.Comments[0].Body != wantBody {
		t.Fatalf("comment body altered after add: %+v", prAdd.Comments)
	}
	countsAdd := map[string]uint32{}
	for _, rx := range prAdd.Comments[0].Reactions {
		countsAdd[rx.Key] = rx.Count
	}
	if countsAdd["rocket"] != 2 || countsAdd["thumbs_up"] != 1 {
		t.Fatalf("unexpected counts after add: %+v", countsAdd)
	}

	// Remove thumbs_up reaction and refresh PR -> sibling rocket count & comment body remain intact.
	if del := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/7/comments/77/reactions/thumbs_up", "", ""); del.Code != 200 {
		t.Fatalf("DELETE reaction=%d %s", del.Code, del.Body.String())
	}
	afterDel := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/7?fresh=true", "", "")
	if afterDel.Code != 200 {
		t.Fatalf("GET pr after del=%d %s", afterDel.Code, afterDel.Body.String())
	}
	var prDel gitservice.PrDetail
	if err := json.Unmarshal(afterDel.Body.Bytes(), &prDel); err != nil {
		t.Fatal(err)
	}
	if len(prDel.Comments) != 1 || prDel.Comments[0].Body != wantBody {
		t.Fatalf("comment body altered after delete: %+v", prDel.Comments)
	}
	countsDel := map[string]uint32{}
	for _, rx := range prDel.Comments[0].Reactions {
		countsDel[rx.Key] = rx.Count
	}
	if countsDel["rocket"] != 2 || countsDel["thumbs_up"] != 0 {
		t.Fatalf("unexpected counts after delete: %+v", countsDel)
	}
}
