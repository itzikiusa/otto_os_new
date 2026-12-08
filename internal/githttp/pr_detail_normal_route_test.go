package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
)

// TestRepoPRDetailFreshAndReviewersNormalRoute verifies PR detail/checks
// manual refresh (`?fresh=true`) and everyday reviewer editing
// (`PUT /api/v1/repos/{id}/prs/{number}/reviewers`) over the existing shared
// Go/Wails provider transport and auth policy.
func TestRepoPRDetailFreshAndReviewersNormalRoute(t *testing.T) {
	var prCalls, ciCalls, addCalls, delCalls atomic.Int32
	var mu sync.Mutex
	var addedReviewers, removedReviewers []string
	cache := gitservice.NewProviderPageCache()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-detail-tok" {
			t.Errorf("missing host credential on %s %s", r.Method, r.URL.Path)
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/12":
			seq := prCalls.Add(1)
			title := "Initial PR title"
			sha := "aaaa1111"
			if seq == 2 {
				title = "Refreshed PR title"
				sha = "bbbb2222"
			} else if seq >= 3 {
				title = "Post-reviewers PR title"
				sha = "bbbb2222"
			}
			_, _ = w.Write([]byte(`{"number":12,"title":"` + title + `","body":"desc","state":"open","draft":false,"mergeable":true,"user":{"login":"alice"},"head":{"ref":"feat/a","sha":"` + sha + `"},"base":{"ref":"main"},"updated_at":"2026-10-02T10:00:00Z","html_url":"https://github.com/acme/project/pull/12","labels":[]}`))
		case r.Method == "GET" && (r.URL.Path == "/repos/acme/project/issues/12/comments" || r.URL.Path == "/repos/acme/project/pulls/12/comments" || r.URL.Path == "/repos/acme/project/pulls/12/reviews"):
			_, _ = w.Write([]byte(`[]`))
		case r.Method == "GET" && (r.URL.Path == "/repos/acme/project/commits/aaaa1111/check-runs" || r.URL.Path == "/repos/acme/project/commits/bbbb2222/check-runs"):
			ciCalls.Add(1)
			conclusion := "in_progress"
			status := "in_progress"
			if r.URL.Path == "/repos/acme/project/commits/bbbb2222/check-runs" {
				status = "completed"
				conclusion = "success"
			}
			_, _ = w.Write([]byte(`{"check_runs":[{"name":"ci/build","status":"` + status + `","conclusion":"` + conclusion + `","html_url":"https://ci.invalid/1"}]}`))
		case r.Method == "GET" && (r.URL.Path == "/repos/acme/project/commits/aaaa1111/status" || r.URL.Path == "/repos/acme/project/commits/bbbb2222/status"):
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case r.Method == "POST" && r.URL.Path == "/repos/acme/project/pulls/12/requested_reviewers":
			addCalls.Add(1)
			var payload struct {
				Reviewers []string `json:"reviewers"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode add reviewers: %v", err)
			}
			mu.Lock()
			addedReviewers = payload.Reviewers
			mu.Unlock()
			_, _ = w.Write([]byte(`{"number":12}`))
		case r.Method == "DELETE" && r.URL.Path == "/repos/acme/project/pulls/12/requested_reviewers":
			delCalls.Add(1)
			var payload struct {
				Reviewers []string `json:"reviewers"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode remove reviewers: %v", err)
			}
			mu.Lock()
			removedReviewers = payload.Reviewers
			mu.Unlock()
			w.WriteHeader(200)
		case r.Method == "GET" && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"id":1,"login":"octocat"}`))
		default:
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	f := fixtureHTTP(t, func(o *Options) {
		o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
				Client: &http.Client{Transport: providerTransport{server.URL}},
				Cache:  cache,
			}), nil
		}
	})
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	acctResp := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Alice GH","username":"alice","token":"fixture-detail-tok"}`, "")
	if acctResp.Code != 200 {
		t.Fatalf("create account: %d %s", acctResp.Code, acctResp.Body.String())
	}
	repo := register(t, f)

	// 1) PR detail warm cache hit vs ?fresh=true manual refresh + malformed fresh rejection.
	d1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	if d1.Code != 200 || prCalls.Load() != 1 {
		t.Fatalf("initial PR detail: code=%d prCalls=%d body=%s", d1.Code, prCalls.Load(), d1.Body.String())
	}
	dWarm := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	if dWarm.Code != 200 || prCalls.Load() != 1 {
		t.Fatalf("warm PR detail expected cache hit: code=%d prCalls=%d", dWarm.Code, prCalls.Load())
	}
	badFresh := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12?fresh=oops", "", "")
	if badFresh.Code != 400 || prCalls.Load() != 1 {
		t.Fatalf("bad fresh query must fail 400 without upstream call: code=%d prCalls=%d", badFresh.Code, prCalls.Load())
	}
	dFresh := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12?fresh=true", "", "")
	if dFresh.Code != 200 || prCalls.Load() != 2 {
		t.Fatalf("fresh PR detail: code=%d prCalls=%d body=%s", dFresh.Code, prCalls.Load(), dFresh.Body.String())
	}
	var detail gitservice.PrDetail
	if err := json.Unmarshal(dFresh.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Title != "Refreshed PR title" || detail.HeadSHA == nil || *detail.HeadSHA != "bbbb2222" {
		t.Fatalf("fresh PR detail returned stale data: %+v", detail)
	}

	// 2) Checks ?fresh=true invalidates repo scope and returns refreshed CI + checks rows.
	checksResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12/checks?fresh=true", "", "")
	if checksResp.Code != 200 || prCalls.Load() != 3 || ciCalls.Load() < 2 {
		t.Fatalf("fresh PR checks: code=%d prCalls=%d ciCalls=%d body=%s", checksResp.Code, prCalls.Load(), ciCalls.Load(), checksResp.Body.String())
	}
	var checksPayload struct {
		CI     gitservice.CIStatus  `json:"ci"`
		Checks []gitservice.PrCheck `json:"checks"`
	}
	if err := json.Unmarshal(checksResp.Body.Bytes(), &checksPayload); err != nil {
		t.Fatal(err)
	}
	if checksPayload.CI.State != "success" || len(checksPayload.Checks) != 1 || checksPayload.Checks[0].Name != "ci/build" {
		t.Fatalf("unexpected checks payload: %+v", checksPayload)
	}

	// 3) PUT /reviewers: Viewer denied 403, invalid bodies rejected 400 before provider calls, valid edit normalizes & invalidates cache.
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	viewerDenied := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/reviewers", `{"add":["bob"]}`, "other")
	if viewerDenied.Code != 403 || addCalls.Load() != 0 || delCalls.Load() != 0 {
		t.Fatalf("viewer must be denied PUT /reviewers: code=%d add=%d del=%d", viewerDenied.Code, addCalls.Load(), delCalls.Load())
	}
	for _, bad := range []string{`{}`, `{"add":["@Bob"],"remove":["bob"]}`} {
		got := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/reviewers", bad, "")
		if got.Code != 400 || addCalls.Load() != 0 || delCalls.Load() != 0 {
			t.Fatalf("bad reviewers body %s: code=%d add=%d del=%d", bad, got.Code, addCalls.Load(), delCalls.Load())
		}
	}
	okEdit := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/12/reviewers", `{"add":[" @Bob ","bob"],"remove":["@Carl"]}`, "")
	if okEdit.Code != 204 || addCalls.Load() != 1 || delCalls.Load() != 1 {
		t.Fatalf("valid reviewers edit: code=%d add=%d del=%d body=%s", okEdit.Code, addCalls.Load(), delCalls.Load(), okEdit.Body.String())
	}
	mu.Lock()
	gotAdd, gotRem := append([]string(nil), addedReviewers...), append([]string(nil), removedReviewers...)
	mu.Unlock()
	if !reflect.DeepEqual(gotAdd, []string{"Bob"}) || !reflect.DeepEqual(gotRem, []string{"Carl"}) {
		t.Fatalf("unexpected normalized reviewer wire payloads: add=%v remove=%v", gotAdd, gotRem)
	}
	// Immediate follow-up GET /prs/12 must bypass invalidated cache and refetch.
	afterEdit := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
	if afterEdit.Code != 200 || prCalls.Load() != 4 {
		t.Fatalf("post-reviewers PR detail must refetch after cache invalidation: code=%d prCalls=%d", afterEdit.Code, prCalls.Load())
	}
}
