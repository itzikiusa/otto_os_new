package gitservice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGitlabNestedProjectListReviewersAndContextPosition(t *testing.T) {
	var mu sync.Mutex
	writes := map[string]map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "fixture" || r.Header.Get("Authorization") != "" {
			t.Error(r.Header)
		}
		key := r.Method + " " + r.URL.EscapedPath()
		if r.Method != "GET" {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			writes[key] = body
			mu.Unlock()
		}
		switch key {
		case "GET /api/v4/user":
			io.WriteString(w, `{"id":1,"username":"fixture"}`)
		case "GET /api/v4/projects/team%2Fsub%2Fapp/merge_requests":
			w.Header().Set("X-Next-Page", "2")
			io.WriteString(w, `[{"iid":7,"title":"Draft: title","state":"opened"}]`)
		case "GET /api/v4/users":
			if r.URL.Query().Get("username") == "alice" {
				io.WriteString(w, `[{"id":12}]`)
			} else {
				io.WriteString(w, `[]`)
			}
		case "POST /api/v4/projects/team%2Fsub%2Fapp/merge_requests":
			io.WriteString(w, `{"iid":8,"title":"Draft: title","state":"opened"}`)
		case "GET /api/v4/projects/team%2Fsub%2Fapp/merge_requests/8":
			io.WriteString(w, `{"diff_refs":{"base_sha":"base","start_sha":"start","head_sha":"head"}}`)
		case "POST /api/v4/projects/team%2Fsub%2Fapp/merge_requests/8/discussions":
			io.WriteString(w, `{"id":"a1b2","notes":[{"id":9,"body":"comment","position":{"old_path":"file","new_path":"file","new_line":4,"old_line":3}}]}`)
		default:
			t.Error(key)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	base := server.URL
	client := NewGitlab("fixture", &base, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	remote := RemoteRef{"team/sub", "app"}
	ctx := context.Background()
	page, err := client.ListPRs(ctx, remote, "open", 1, 50)
	if err != nil || !page.HasMore || len(page.Items) != 1 || page.Items[0].Title != "title" || page.Items[0].Draft == nil || !*page.Items[0].Draft {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	reviewers := []string{"alice", "missing"}
	draft := true
	summary, err := client.CreatePR(ctx, remote, CreatePrRequest{Title: "title", Draft: &draft, Reviewers: &reviewers})
	if err != nil || len(summary.ReviewerWarnings) != 1 {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	path := "file"
	line, old := uint32(4), uint32(3)
	comment, err := client.Comment(ctx, remote, 8, NewPrCommentRequest{Body: "comment", Path: &path, Line: &line, OldLine: &old})
	if err != nil || comment.ID != "a1b2" {
		t.Fatalf("comment=%+v err=%v", comment, err)
	}
	mu.Lock()
	defer mu.Unlock()
	create := writes["POST /api/v4/projects/team%2Fsub%2Fapp/merge_requests"]
	if create["title"] != "Draft: title" || len(create["reviewer_ids"].([]any)) != 1 {
		t.Fatal(create)
	}
	position := writes["POST /api/v4/projects/team%2Fsub%2Fapp/merge_requests/8/discussions"]["position"].(map[string]any)
	if position["old_line"] != float64(3) || position["new_line"] != float64(4) || position["head_sha"] != "head" {
		t.Fatal(position)
	}
}
func TestGitlabRebaseChecksUncachedPinThenPinsRewrittenHead(t *testing.T) {
	var reads int
	var merged map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/rebase") {
			w.WriteHeader(202)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/merge") {
			_ = json.NewDecoder(r.Body).Decode(&merged)
			io.WriteString(w, "{}")
			return
		}
		if r.URL.Query().Get("include_rebase_in_progress") != "true" {
			t.Error("rebase decision used cached MR")
		}
		reads++
		switch reads {
		case 1:
			io.WriteString(w, `{"sha":"abcdef012345"}`)
		case 2:
			io.WriteString(w, `{"rebase_in_progress":true}`)
		default:
			io.WriteString(w, `{"rebase_in_progress":false,"sha":"bbbbbbb123456"}`)
		}
	}))
	defer server.Close()
	base := server.URL
	client := NewGitlab("fixture", &base, ProviderHTTPOptions{Cache: NewProviderPageCache(), Sleep: func(context.Context, time.Duration) error { return nil }})
	expected := "abcdef0"
	if err := client.MergePinned(context.Background(), RemoteRef{"acme", "app"}, 7, "rebase", true, &expected); err != nil {
		t.Fatal(err)
	}
	if merged["sha"] != "bbbbbbb123456" || merged["should_remove_source_branch"] != true || reads != 3 {
		t.Fatalf("merged=%v reads=%d", merged, reads)
	}
	errorKind(t, client.ResolvePRThread(context.Background(), RemoteRef{"acme", "app"}, 7, "../users", true), core.Invalid)
}
func TestGitlabRequestUsesSourceWHATWGCanonicalizationForStoredBase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v4/user" {
			t.Error(r.URL.Path)
		}
		io.WriteString(w, `{"username":"fixture"}`)
	}))
	defer server.Close()
	base := "  " + server.URL
	client := NewGitlab("fixture-secret", &base, ProviderHTTPOptions{Cache: NewProviderPageCache()})
	check, err := client.VerifyToken(context.Background())
	if err != nil || check.Login != "fixture" {
		t.Fatalf("stored valid base %v %+v", err, check)
	}
}
