package product

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"sync/atomic"
	"testing"
)

func TestJiraContextUsesActualClientAndSourceTimestampKeyCacheBound(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("expand") != "changelog,names,renderedFields" || r.URL.Query().Get("fields") != "*all" {
			t.Error(r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(issueJSON("body")))
	}))
	defer server.Close()
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	a, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Jira", BaseURL: server.URL, TokenRef: "token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.secrets.Put("token", "tok"); e != nil {
		t.Fatal(e)
	}
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", SourceKey: "KEY", AccountID: a.ID, TreeKind: "story"})
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		doc, e := svc.BuildAgentContext(ctx, story.ID, nil)
		if e != nil || !strings.Contains(doc, "## Full Jira context\n\n**Status:** Open") {
			t.Fatal(doc, e)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("cache miss", calls.Load())
	}
	if _, e = repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{Title: ptr("changed")}); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.BuildAgentContext(ctx, story.ID, nil); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 2 {
		t.Fatal("stale cache retained", calls.Load())
	}
	for i := 0; i < 65; i++ {
		s, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", SourceKey: "KEY", AccountID: a.ID, TreeKind: "story"})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = svc.BuildAgentContext(ctx, s.ID, nil); e != nil {
			t.Fatal(e)
		}
	}
	svc.contextMu.Lock()
	n := len(svc.contextCache)
	svc.contextMu.Unlock()
	if n != 64 {
		t.Fatal(n)
	}
}
func TestJiraContextFormatsAllSourceMetadataAndCapsFieldsAndRecentHistory(t *testing.T) {
	full := issues.IssueFull{Status: "Open", Assignee: &issues.JiraUser{DisplayName: "Assignee"}, Reporter: &issues.JiraUser{DisplayName: "Reporter"}, Priority: ptr("High"), Labels: []string{"one", "two"}, Links: []issues.JiraLink{{Rel: "blocks", Key: "KEY-1", Summary: "Summary", Status: "Done"}}, Attachments: []issues.JiraAttachment{{Filename: "image.png", MIME: "image/png", Size: 42}}}
	full.Fields = append(full.Fields, issues.JiraField{Name: "empty", Value: " \t"})
	for i := 0; i < 55; i++ {
		full.Fields = append(full.Fields, issues.JiraField{Name: fmt.Sprintf("field%02d", i), Value: "a|b\nc"})
	}
	for i := 0; i < 22; i++ {
		full.Comments = append(full.Comments, issues.IssueComment{Author: fmt.Sprintf("comment%02d", i), Created: "date", BodyMD: "body"})
		full.History = append(full.History, issues.JiraChangelogEntry{Author: fmt.Sprintf("history%02d", i), Created: "date", Items: []issues.JiraChangeItem{{Field: "status", From: "from", To: "to"}}})
	}
	doc := renderJiraContext(full)
	for _, part := range []string{"**Assignee:** Assignee  \n", "**Reporter:** Reporter  \n", "**Priority:** High  \n", "**Labels:** one, two  \n", "| field49 | a\\|b c |", "- **blocks** KEY-1 — Summary *(Done)*", "**comment02** (date):\nbody", "- history02 changed **status**: `from` → `to` (date)", "- image.png · image/png · 42 bytes"} {
		if !strings.Contains(doc, part) {
			t.Fatal("missing", part, doc)
		}
	}
	for _, absent := range []string{"field50", "| empty |", "comment00", "comment01", "history00", "history01"} {
		if strings.Contains(doc, absent) {
			t.Fatal("unbounded section", absent)
		}
	}
}
