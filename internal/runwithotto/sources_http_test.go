package runwithotto

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/issues"
	"otto/internal/secrets"
)

func TestActualSourceIssueAccountOrderAndConfluenceReadUseOwnedHTTP(t *testing.T) {
	src, s := sourceFixture(t)
	ctx := context.Background()
	owner, e := identity.New(s.o.Store).Create(ctx, "source-owner", "", "Owner", false)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	requests := []string{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		if r.Header.Get("Authorization") == "" {
			t.Error("concrete Issue client omitted synthetic authorization")
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/bad/") {
			http.Error(w, `{"message":"not this site"}`, 403)
			return
		}
		if strings.Contains(r.URL.Path, "/content/") {
			json.NewEncoder(w).Encode(map[string]any{"id": "42", "title": "Spec", "space": map[string]any{"key": "ENG"}, "body": map[string]any{"storage": map[string]any{"value": "<p>Hello <b>world</b></p>"}}, "version": map[string]any{"number": 1}})
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/issue/PROJ-1") {
			t.Error("unexpected source peer path")
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "10001", "key": "PROJ-1", "fields": map[string]any{"summary": "Fix it", "status": map[string]any{"name": "Open"}, "issuetype": map[string]any{"name": "Bug"}, "description": sourceFixtureADF("Source body"), "labels": []string{"alpha", "beta"}, "comment": map[string]any{"comments": []any{map[string]any{"body": sourceFixtureADF("Comment one")}}}}})
	}))
	defer peer.Close()
	store := s.o.Secrets.(*secrets.FileStore)
	if e = store.Put("bad-token", "synthetic-bad"); e != nil {
		t.Fatal(e)
	}
	if e = store.Put("good-token", "synthetic-good"); e != nil {
		t.Fatal(e)
	}
	for _, a := range []issues.NewIssueAccount{{UserID: owner.ID, Provider: issues.Jira, Label: "missing", Email: "fixture@example.invalid", TokenRef: "absent", BaseURL: peer.URL + "/missing"}, {UserID: owner.ID, Provider: issues.Jira, Label: "bad", Email: "fixture@example.invalid", TokenRef: "bad-token", BaseURL: peer.URL + "/bad"}, {UserID: owner.ID, Provider: issues.Jira, Label: "good", Email: "fixture@example.invalid", TokenRef: "good-token", BaseURL: peer.URL + "/good"}} {
		if _, e = src.issues.CreateAccount(ctx, a); e != nil {
			t.Fatal(e)
		}
	}
	run := Run{WorkspaceID: "ws", CreatedBy: owner.ID, SourceKind: SourceJira, SourceRef: "PROJ-1"}
	resolved, e := src.Resolve(ctx, run, RepoRef{})
	if e != nil || resolved.Title != "PROJ-1: Fix it" || resolved.Goal != "Implement and resolve Jira issue PROJ-1: Fix it" || !strings.Contains(resolved.BodyMD, "Labels: alpha, beta") || !strings.Contains(resolved.BodyMD, "Source body") || !strings.Contains(resolved.BodyMD, "Comment one") {
		t.Fatal(resolved, e)
	}
	mu.Lock()
	seen := append([]string{}, requests...)
	requests = nil
	mu.Unlock()
	if len(seen) != 2 || !strings.HasPrefix(seen[0], "/bad/") || !strings.HasPrefix(seen[1], "/good/") {
		t.Fatal("actual account order/missing-token skip", seen)
	}
	run.CreatedBy = "no-owned-account"
	resolved, e = src.Resolve(ctx, run, RepoRef{})
	if e != nil || resolved.Title != "PROJ-1: Fix it" {
		t.Fatal("source daemon-account fallback", resolved, e)
	}
	mu.Lock()
	requests = nil
	mu.Unlock()
	run.CreatedBy = owner.ID
	run.SourceKind = SourceConfluence
	run.SourceRef = "42"
	resolved, e = src.Resolve(ctx, run, RepoRef{})
	if e != nil || resolved.Title != "Spec" || resolved.BodyMD != "Hello world" || resolved.Goal != "Act on the Confluence page: Spec" {
		t.Fatal(resolved, e)
	}
	mu.Lock()
	seen = append([]string{}, requests...)
	mu.Unlock()
	if len(seen) != 2 || !strings.HasPrefix(seen[0], "/bad/") || !strings.HasPrefix(seen[1], "/good/") {
		t.Fatal(seen)
	}
}
func TestSourceMissingIssueAccountsAndHTMLCleanupErrorsStayExplicit(t *testing.T) {
	src, _ := sourceFixture(t)
	_, e := src.Resolve(context.Background(), Run{WorkspaceID: "ws", SourceKind: SourceJira, SourceRef: "PROJ-1"}, RepoRef{})
	sourceProblem(t, e, core.Invalid)
	if e == nil || !strings.Contains(e.Error(), "no Jira/Confluence account configured") {
		t.Fatal(e)
	}
	if got := stripTags("<p>Hello <b>world</b></p>"); got != "Hello world" {
		t.Fatal(got)
	}
	if got := stripTags("a <unfinished"); got != "a " {
		t.Fatal(got)
	}
}

func sourceFixtureADF(text string) map[string]any {
	return map[string]any{"type": "doc", "version": 1, "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": text}}}}}
}
