package product

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"strings"
	"sync/atomic"
	"testing"
)

func issueJSON(text string) string {
	return `{"id":"10001","key":"PROJ-5","fields":{"summary":"Login feature","status":{"name":"Open"},"issuetype":{"name":"Story"},"assignee":null,"description":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"` + text + `"}]}]}}}`
}
func TestSourceRefreshStoryAddsVersionWhenBodyChanges(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/api/3/issue/PROJ-5" {
			t.Error(r.URL.Path)
			w.WriteHeader(404)
			return
		}
		body := "Version 1"
		if calls.Add(1) > 1 {
			body = "Version 2 - updated"
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(issueJSON(body)))
	}))
	defer server.Close()
	repo, svc := serviceFixture(t)
	ctx := context.Background()
	account, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Jira", BaseURL: server.URL, TokenRef: "token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.secrets.Put("token", "tok"); e != nil {
		t.Fatal(e)
	}
	first, e := svc.ImportStory(ctx, "ws", ImportStoryReq{SourceKind: "jira", AccountID: account.ID, SourceKey: "PROJ-5"}, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if first.Counts.Versions != 1 {
		t.Fatal(first)
	}
	second, e := svc.RefreshStory(ctx, first.Story.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if second.Counts.Versions != 2 {
		t.Fatal(second)
	}
	if second.Source == nil || !strings.Contains(second.Source.BodyMD, "Version 2 - updated") {
		t.Fatal(second)
	}
	events, e := repo.ListEvents(ctx, first.Story.ID, ptr("source"))
	if e != nil {
		t.Fatal(e)
	}
	if len(events) != 2 {
		t.Fatal(events)
	}
	if events[1].Kind != "refreshed" {
		t.Fatal(events)
	}
}
func TestSourceRefreshStoryNoNewVersionWhenBodyUnchanged(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(issueJSON("Same body")))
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
	first, e := svc.ImportStory(ctx, "ws", ImportStoryReq{SourceKind: "jira", AccountID: a.ID, SourceKey: "PROJ-5"}, "owner")
	if e != nil {
		t.Fatal(e)
	}
	second, e := svc.RefreshStory(ctx, first.Story.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if second.Counts.Versions != 1 {
		t.Fatal(second)
	}
	events, e := repo.ListEvents(ctx, first.Story.ID, ptr("source"))
	if e != nil {
		t.Fatal(e)
	}
	if len(events) != 1 {
		t.Fatal(events)
	}
	if events[0].Kind != "imported" {
		t.Fatal(events)
	}
}
func TestSourceRawPageVersionReadsImportAndPublishRows(t *testing.T) {
	if n := rawPageVersion(ptr(`{"id":"1","version":7,"title":"t"}`)); n == nil || *n != 7 {
		t.Fatal(n)
	}
	if n := rawPageVersion(ptr(`{"version":8}`)); n == nil || *n != 8 {
		t.Fatal(n)
	}
	if n := rawPageVersion(ptr(`{"key":"PROJ-1"}`)); n != nil {
		t.Fatal(n)
	}
	if n := rawPageVersion(ptr("not json")); n != nil {
		t.Fatal(n)
	}
	if n := rawPageVersion(nil); n != nil {
		t.Fatal(n)
	}
	for _, raw := range []string{`{"version":-0}`, `{"version":7.0}`, `{"version":7e0}`, `{"version":9223372036854775808}`, `{"version":1e400}`, `{"version":7,"unknown":"\ud800"}`} {
		if n := rawPageVersion(&raw); n != nil {
			t.Fatal(raw, n)
		}
	}
}
func TestConfluenceRefreshRetainsVersionAdvanceWithUnchangedMarkdown(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wiki/rest/api/content/42" {
			t.Error(r.URL.Path)
			w.WriteHeader(404)
			return
		}
		version := "1"
		if calls.Add(1) > 1 {
			version = "2"
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"42","title":"Page","version":{"number":` + version + `},"space":{"key":"TEAM"},"body":{"storage":{"value":"<p>Same body</p>"}}}`))
	}))
	defer server.Close()
	_, svc := serviceFixture(t)
	ctx := context.Background()
	a, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Confluence", BaseURL: server.URL, TokenRef: "token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.secrets.Put("token", "tok"); e != nil {
		t.Fatal(e)
	}
	first, e := svc.ImportStory(ctx, "ws", ImportStoryReq{SourceKind: "confluence", AccountID: a.ID, SourceKey: "42"}, "owner")
	if e != nil || first.Source == nil || first.Story.IssueType == nil || *first.Story.IssueType != "page" {
		t.Fatal(first, e)
	}
	second, e := svc.RefreshStory(ctx, first.Story.ID, "owner")
	if e != nil || second.Counts.Versions != 2 || second.Source == nil || second.Source.BodyMD != first.Source.BodyMD {
		t.Fatal(second, e)
	}
	n := rawPageVersion(second.Source.RawJSON)
	if n == nil || *n != 2 {
		t.Fatal(n)
	}
	third, e := svc.RefreshStory(ctx, first.Story.ID, "owner")
	if e != nil || third.Counts.Versions != 2 {
		t.Fatal(third, e)
	}
}
func TestFetchSourceMissingTokenAndUnsupportedKindNeverRequestsPeer(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	defer server.Close()
	_, svc := serviceFixture(t)
	ctx := context.Background()
	a, e := svc.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Jira", BaseURL: server.URL, TokenRef: "token"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = svc.ImportStory(ctx, "ws", ImportStoryReq{SourceKind: "jira", AccountID: a.ID, SourceKey: "PROJ-1"}, "owner"); e == nil {
		t.Fatal("missing token accepted")
	}
	if e = svc.secrets.Put("token", "tok"); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.ImportStory(ctx, "ws", ImportStoryReq{SourceKind: "unsupported", AccountID: a.ID}, "owner"); e == nil {
		t.Fatal("unsupported kind accepted")
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected provider I/O", calls.Load())
	}
}
