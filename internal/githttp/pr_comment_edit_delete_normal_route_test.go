package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"sync/atomic"
	"testing"
)

// TestRepoPRCommentEditDeleteNormalRoute verifies everyday PR comment edit &
// delete (`PATCH`/`DELETE /api/v1/repos/{id}/prs/{number}/comments/{cid}`)
// through the existing Go/Wails authorized provider transport and owner-only
// semantics: workspace Editor + S4 account-owner gating, PR-scoped comment
// lookup, review-summary refusal, forge 403 propagation, and cache invalidation.
func TestRepoPRCommentEditDeleteNormalRoute(t *testing.T) {
	var prCalls, patchCalls, delCalls atomic.Int32
	cache := gitservice.NewProviderPageCache()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-comment-tok" {
			t.Errorf("missing host credential on %s %s", r.Method, r.URL.Path)
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"id":1,"login":"alice"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/12":
			prCalls.Add(1)
			_, _ = w.Write([]byte(`{"number":12,"title":"PR 12","body":"desc","state":"open","draft":false,"mergeable":true,"user":{"login":"alice"},"head":{"ref":"feat/a","sha":"aaaa1111"},"base":{"ref":"main"},"updated_at":"2026-10-02T10:00:00Z","html_url":"https://github.com/acme/project/pull/12","labels":[]}`))
		case r.Method == "GET" && (r.URL.Path == "/repos/acme/project/issues/12/comments" || r.URL.Path == "/repos/acme/project/pulls/12/comments" || r.URL.Path == "/repos/acme/project/pulls/12/reviews"):
			_, _ = w.Write([]byte(`[]`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/commits/aaaa1111/check-runs":
			_, _ = w.Write([]byte(`{"check_runs":[]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/commits/aaaa1111/status":
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/comments/101":
			_, _ = w.Write([]byte(`{"id":101,"pull_request_url":"https://api.github.com/repos/acme/project/pulls/12","path":"main.go","line":14,"side":"RIGHT","user":{"login":"alice"},"body":"old text","created_at":"2026-10-02T10:00:00Z"}`))
		case r.Method == "PATCH" && r.URL.Path == "/repos/acme/project/pulls/comments/101":
			patchCalls.Add(1)
			var payload struct {
				Body string `json:"body"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode patch body: %v", err)
			}
			_, _ = w.Write([]byte(`{"id":101,"pull_request_url":"https://api.github.com/repos/acme/project/pulls/12","path":"main.go","line":14,"side":"RIGHT","user":{"login":"alice"},"body":"` + payload.Body + `","created_at":"2026-10-02T10:00:00Z"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/comments/102":
			_, _ = w.Write([]byte(`{"id":102,"pull_request_url":"https://api.github.com/repos/acme/project/pulls/12","user":{"login":"bob"},"body":"bobs comment"}`))
		case r.Method == "PATCH" && r.URL.Path == "/repos/acme/project/pulls/comments/102":
			patchCalls.Add(1)
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"message":"You do not have permission to edit this comment"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/comments/999":
			_, _ = w.Write([]byte(`{"id":999,"pull_request_url":"https://api.github.com/repos/acme/project/pulls/88","user":{"login":"alice"},"body":"other pr"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/issues/comments/999":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/pulls/comments/202":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"message":"Not Found"}`))
		case r.Method == "GET" && r.URL.Path == "/repos/acme/project/issues/comments/202":
			_, _ = w.Write([]byte(`{"id":202,"issue_url":"https://api.github.com/repos/acme/project/issues/12","user":{"login":"alice"},"body":"general comment"}`))
		case r.Method == "DELETE" && r.URL.Path == "/repos/acme/project/issues/comments/202":
			delCalls.Add(1)
			w.WriteHeader(204)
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
		`{"provider":"github","label":"Alice GH","username":"alice","token":"fixture-comment-tok"}`, "")
	if acctResp.Code != 200 {
		t.Fatalf("create account: %d %s", acctResp.Code, acctResp.Body.String())
	}
	repo := register(t, f)

	// Seed cached PR detail before comment mutations.
	if d := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", ""); d.Code != 200 || prCalls.Load() != 1 {
		t.Fatalf("seed PR detail: code=%d prCalls=%d", d.Code, prCalls.Load())
	}

	// 1) Workspace Viewer and non-owner workspace Editor are both denied 403 with 0 upstream writes.
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if got := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID+"/prs/12/comments/101", `{"body":"hijack"}`, "other"); got.Code != 403 || patchCalls.Load() != 0 {
		t.Fatalf("viewer PATCH denied expected: code=%d patch=%d", got.Code, patchCalls.Load())
	}
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	if got := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/comments/202", "", "other"); got.Code != 403 || delCalls.Load() != 0 {
		t.Fatalf("foreign account owner DELETE denied expected: code=%d del=%d", got.Code, delCalls.Load())
	}

	// 2) Empty body and GitHub review summary id fail 400; foreign-PR comment returns 404 without mutating.
	if got := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID+"/prs/12/comments/101", `{"body":"   "}`, ""); got.Code != 400 || patchCalls.Load() != 0 {
		t.Fatalf("empty body expected 400: code=%d patch=%d", got.Code, patchCalls.Load())
	}
	if got := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID+"/prs/12/comments/review-55", `{"body":"edit"}`, ""); got.Code != 400 || patchCalls.Load() != 0 {
		t.Fatalf("review summary expected 400: code=%d patch=%d", got.Code, patchCalls.Load())
	}
	if got := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/comments/999", "", ""); got.Code != 404 || delCalls.Load() != 0 {
		t.Fatalf("other-PR comment expected 404: code=%d del=%d", got.Code, delCalls.Load())
	}

	// 3) Ordinary owner edit of inline review comment returns updated PrComment with can_edit=true and invalidates cache.
	edited := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID+"/prs/12/comments/101", `{"body":"updated review note"}`, "")
	if edited.Code != 200 || patchCalls.Load() != 1 {
		t.Fatalf("edit review comment: code=%d patch=%d body=%s", edited.Code, patchCalls.Load(), edited.Body.String())
	}
	var pc gitservice.PrComment
	if err := json.Unmarshal(edited.Body.Bytes(), &pc); err != nil {
		t.Fatal(err)
	}
	if pc.ID != "101" || pc.Body != "updated review note" || !pc.CanEdit || pc.Path == nil || *pc.Path != "main.go" || pc.Line == nil || *pc.Line != 14 {
		t.Fatalf("unexpected edited comment: %+v", pc)
	}
	if afterEdit := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", ""); afterEdit.Code != 200 || prCalls.Load() != 2 {
		t.Fatalf("post-edit PR detail must refetch: code=%d prCalls=%d", afterEdit.Code, prCalls.Load())
	}

	// 4) Editing another author's comment propagates forge 403 Forbidden cleanly.
	if foreignAuthor := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID+"/prs/12/comments/102", `{"body":"nope"}`, ""); foreignAuthor.Code != 403 {
		t.Fatalf("foreign author edit expected 403: code=%d body=%s", foreignAuthor.Code, foreignAuthor.Body.String())
	}

	// 5) Ordinary owner delete of issue comment returns 204 and invalidates cached PR detail.
	deleted := request(t, f, "DELETE", "/api/v1/repos/"+repo.ID+"/prs/12/comments/202", "", "")
	if deleted.Code != 204 || delCalls.Load() != 1 {
		t.Fatalf("delete issue comment: code=%d del=%d body=%s", deleted.Code, delCalls.Load(), deleted.Body.String())
	}
	if afterDel := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", ""); afterDel.Code != 200 || prCalls.Load() != 3 {
		t.Fatalf("post-delete PR detail must refetch: code=%d prCalls=%d", afterDel.Code, prCalls.Load())
	}
}
