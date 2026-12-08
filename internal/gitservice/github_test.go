package gitservice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestGithubWireListCreateCommentAndPinnedMergeContracts(t *testing.T) {
	var mu sync.Mutex
	writes := map[string]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing credential")
		}
		if r.URL.Path != "/graphql" && r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			t.Error("missing API version")
		}
		key := r.Method + " " + r.URL.Path
		if r.Method != "GET" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			writes[key] = body
			mu.Unlock()
		}
		switch key {
		case "GET /user":
			io.WriteString(w, `{"id":1,"login":"alice"}`)
		case "GET /repos/acme/app/pulls":
			if r.URL.Query().Get("state") != "closed" || r.URL.Query().Get("page") != "2" {
				t.Error(r.URL.RawQuery)
			}
			w.Header().Set("Link", `<https://example.invalid/next>; rel="next"`)
			io.WriteString(w, `[{"number":7,"title":"merged","state":"closed","merged_at":"2026-01-01T00:00:00Z"},{"number":8,"title":"declined","state":"closed"}]`)
		case "POST /repos/acme/app/pulls":
			io.WriteString(w, `{"number":9,"title":"new","state":"open","head":{"sha":"abcdef012345"}}`)
		case "POST /repos/acme/app/pulls/9/requested_reviewers":
			w.WriteHeader(403)
			io.WriteString(w, `{"message":"missing scope"}`)
		case "POST /repos/acme/app/pulls/9/comments":
			io.WriteString(w, `{"id":12,"body":"inline"}`)
		case "GET /repos/acme/app/pulls/9":
			io.WriteString(w, `{"number":9,"head":{"ref":"fix#123","repo":{"full_name":"fork/app"}}}`)
		case "PUT /repos/acme/app/pulls/9/merge":
			io.WriteString(w, `{"merged":true}`)
		default:
			t.Errorf("unexpected request %s", key)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := newGithubWithBase("fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	ctx := context.Background()
	remote := RemoteRef{"acme", "app"}
	page, err := client.ListPRs(ctx, remote, "merged", 2, 50)
	if err != nil || !page.HasMore || len(page.Items) != 1 || page.Items[0].Number != 7 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	reviewers := []string{"alice"}
	summary, err := client.CreatePR(ctx, remote, CreatePrRequest{Title: "new", Description: "body", SourceBranch: "feature", TargetBranch: "main", Reviewers: &reviewers})
	if err != nil || summary.Number != 9 || len(summary.ReviewerWarnings) != 1 {
		t.Fatalf("create=%+v err=%v", summary, err)
	}
	side, path, sha := "old", "file", "abcdef012345"
	line := uint32(4)
	if _, err = client.Comment(ctx, remote, 9, NewPrCommentRequest{Body: "inline", Path: &path, Line: &line, Side: &side, CommitID: &sha}); err != nil {
		t.Fatal(err)
	}
	if err = client.MergePinned(ctx, remote, 9, "squash", true, &sha); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if writes["POST /repos/acme/app/pulls/9/comments"]["side"] != "LEFT" || writes["PUT /repos/acme/app/pulls/9/merge"]["sha"] != sha {
		t.Fatal(writes)
	}
	if _, ok := writes["POST /repos/acme/app/pulls"]["reviewers"]; ok {
		t.Fatal("reviewers incorrectly sent in create payload")
	}
}
func TestGithubDetailUsesEffectiveApprovalsAndConservativeCIRollup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			io.WriteString(w, `{"id":1,"login":"alice"}`)
		case "/repos/acme/app/pulls/7":
			io.WriteString(w, `{"number":7,"state":"open","head":{"sha":"abcdef012345"},"body":"description"}`)
		case "/repos/acme/app/pulls/7/comments", "/repos/acme/app/issues/7/comments":
			io.WriteString(w, `[]`)
		case "/repos/acme/app/pulls/7/reviews":
			io.WriteString(w, `[{"user":{"login":"alice"},"state":"APPROVED"},{"user":{"login":"alice"},"state":"CHANGES_REQUESTED"},{"user":{"login":"bob"},"state":"APPROVED"},{"user":{"login":"bob"},"state":"COMMENTED"}]`)
		case "/repos/acme/app/commits/abcdef012345/check-runs":
			io.WriteString(w, `{"total_count":2,"check_runs":[{"name":"build","status":"completed","conclusion":"success"}]}`)
		case "/repos/acme/app/commits/abcdef012345/status":
			io.WriteString(w, `{"statuses":[{"context":"coverage","state":"failure"}]}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := newGithubWithBase("fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	detail, err := client.GetPR(context.Background(), RemoteRef{"acme", "app"}, 7)
	if err != nil || len(detail.ApprovedBy) != 1 || detail.ApprovedBy[0] != "bob" || detail.CIStatus == nil || *detail.CIStatus != "failure" {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	rows, err := client.ListChecks(context.Background(), RemoteRef{"acme", "app"}, 7)
	if err != nil || len(rows) != 3 || !strings.Contains(rows[1].Name, "not read") {
		t.Fatalf("checks=%+v err=%v", rows, err)
	}
}

func TestGithubMergeDeletesOnlySameRepositoryEncodedRefAndCleanupIsBestEffort(t *testing.T) {
	var deleted string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			io.WriteString(w, `{"head":{"ref":"feat/é+#123","repo":{"full_name":"ACME/APP"}}}`)
		case "PUT":
			io.WriteString(w, `{"merged":true}`)
		case "DELETE":
			deleted = r.URL.EscapedPath()
			w.WriteHeader(403)
			io.WriteString(w, `{"message":"cleanup forbidden"}`)
		}
	}))
	defer server.Close()
	client := newGithubWithBase("fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	if err := client.MergePinned(context.Background(), RemoteRef{"acme", "app"}, 7, "merge", true, nil); err != nil {
		t.Fatal(err)
	}
	if deleted != "/repos/acme/app/git/refs/heads/feat/%C3%A9%2B%23123" {
		t.Fatal(deleted)
	}
}
func TestGithubDiff406DegradesToRealFilesAPIWithMissingPatchCounts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app/pulls/7" {
			if r.Header.Get("Accept") != "application/vnd.github.diff" {
				t.Error(r.Header)
			}
			w.WriteHeader(406)
			io.WriteString(w, `{"message":"the diff exceeded the maximum"}`)
			return
		}
		if r.URL.Path != "/repos/acme/app/pulls/7/files" {
			t.Error(r.URL.Path)
		}
		io.WriteString(w, `[{"filename":"add.txt","status":"added","additions":1,"deletions":0,"patch":"@@ -0,0 +1 @@\n+hello\n"},{"filename":"large.txt","status":"modified","additions":100,"deletions":10},{"filename":"binary.png","status":"modified","additions":0,"deletions":0}]`)
	}))
	defer server.Close()
	client := newGithubWithBase("fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	diff, err := client.GetPRDiff(context.Background(), RemoteRef{"acme", "app"}, 7)
	if err != nil || len(diff.Files) != 3 || diff.Files[1].TooLarge == nil || !diff.Files[2].IsBinary || len(diff.Files[0].Hunks) != 1 || diff.TotalAdded == nil || *diff.TotalAdded != 101 {
		t.Fatalf("diff=%+v err=%v", diff, err)
	}
}
func TestGithubResolvedOutdatedInlineThreadPreservesOriginalAnchor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/app/pulls/7":
			io.WriteString(w, `{"number":7,"head":{"sha":"abcdef012345"}}`)
		case "/repos/acme/app/pulls/7/comments":
			io.WriteString(w, `[{"id":11,"body":"head","path":"file","line":null,"original_line":4,"original_side":"LEFT"},{"id":12,"body":"reply","in_reply_to_id":11,"line":8,"side":"RIGHT"}]`)
		case "/repos/acme/app/issues/7/comments", "/repos/acme/app/pulls/7/reviews":
			io.WriteString(w, `[]`)
		case "/repos/acme/app/commits/abcdef012345/check-runs":
			io.WriteString(w, `{"check_runs":[]}`)
		case "/repos/acme/app/commits/abcdef012345/status":
			io.WriteString(w, `{"statuses":[]}`)
		case "/user":
			io.WriteString(w, `{"id":1,"login":"alice"}`)
		case "/graphql":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if !strings.Contains(body["query"].(string), "reviewThreads") {
				t.Error(body)
			}
			io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[{"id":"thread","isResolved":true,"comments":{"nodes":[{"databaseId":11},{"databaseId":12}]}}]}}}}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := newGithubWithBase("fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	detail, err := client.GetPR(context.Background(), RemoteRef{"acme", "app"}, 7)
	if err != nil || len(detail.Comments) != 1 {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	comment := detail.Comments[0]
	if !comment.Outdated || !comment.Resolved || comment.ThreadID == nil || *comment.ThreadID != "thread" || comment.Line == nil || *comment.Line != 4 || comment.Side == nil || *comment.Side != "old" || len(comment.Replies) != 1 || comment.Replies[0].ThreadID != nil {
		t.Fatalf("thread=%+v", comment)
	}
}
func TestGithubTokenScopesExpiryAndLiteralSearchQuery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			w.Header().Set("X-OAuth-Scopes", "repo, read:org, ")
			w.Header().Set("Github-Authentication-Token-Expiration", "2026-12-31 23:59:59 +0000")
			io.WriteString(w, `{"login":"alice"}`)
		case "/search/repositories":
			if r.URL.Query().Get("q") != "C++ 100% café org:acme" {
				t.Error(r.URL.RawQuery)
			}
			io.WriteString(w, `{"items":[]}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	client := newGithubWithBase("fixture", server.URL, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	check, err := client.VerifyToken(context.Background())
	if err != nil || check.Login != "alice" || len(check.Scopes) != 2 {
		t.Fatalf("check=%+v err=%v", check, err)
	}
	at, err := client.TokenExpiry(context.Background())
	if err != nil || at == nil || !strings.Contains(at.String(), "2026-12-31") {
		t.Fatalf("expiry=%v err=%v", at, err)
	}
	query := "C++ 100% café"
	if _, err := client.ListRepos(context.Background(), "acme", &query); err != nil {
		t.Fatal(err)
	}
}
