package producthttp

import (
	"context"
	"encoding/json"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestSourceProductRelatedReadsFollowStoryWorkspace(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	ctx := context.Background()
	v, e := f.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: "ours", Kind: "source", Title: "Source", BodyMD: "kept body", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	a, e := f.repo.CreateAnalysis(ctx, productrepo.NewAnalysis{StoryID: "ours", Status: "done", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	for _, suffix := range []string{"versions", "analyses", "questions", "notes", "events", "testcases", "transcripts"} {
		path := "/api/v1/product/stories/ours/" + suffix
		if w := f.req(t, "alice", "GET", path); w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if w := f.req(t, "bob", "GET", path); w.Code != 403 {
			t.Errorf("%s foreign: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, c := range []struct{ path, needle string }{{"/api/v1/product/versions/" + v.ID, `"body_md":"kept body"`}, {"/api/v1/product/analyses/" + a.ID, `"agents":[]`}, {"/api/v1/product/stories/ours/inject", `kept body`}} {
		if w := f.req(t, "alice", "GET", c.path); w.Code != 200 || !strings.Contains(w.Body.String(), c.needle) {
			t.Errorf("%s: %d %s", c.path, w.Code, w.Body.String())
		}
		if w := f.req(t, "bob", "GET", c.path); w.Code != 403 {
			t.Errorf("%s foreign: %d %s", c.path, w.Code, w.Body.String())
		}
	}
	w := f.req(t, "alice", "GET", "/api/v1/product/stories/ours/versions")
	if strings.Contains(w.Body.String(), "kept body") {
		t.Fatal("source slim version list inflated full body", w.Body.String())
	}
	for _, suffix := range []string{"questions", "notes", "events", "testcases", "transcripts"} {
		w := f.req(t, "alice", "GET", "/api/v1/product/stories/ours/"+suffix)
		if strings.TrimSpace(w.Body.String()) != "[]" {
			t.Errorf("%s empty array: %s", suffix, w.Body.String())
		}
	}
}
func TestSourceProductReadQueriesExtractBeforeWorkspaceRole(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, c := range []struct{ path, body string }{{"transcripts?summary=true&limit=1", `"items":[]`}, {"transcripts/search?q=needle", `"items":[]`}, {"events?section=analysis", `[]`}} {
		w := f.req(t, "alice", "GET", "/api/v1/product/stories/ours/"+c.path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), c.body) {
			t.Errorf("%s: %d %s", c.path, w.Code, w.Body.String())
		}
	}
	for _, query := range []string{"summary=1", "limit=-1", "limit=", "limit=18446744073709551616", "limit=1&limit=2", "summary=true&summary=false"} {
		w := f.req(t, "bob", "GET", "/api/v1/product/stories/ours/transcripts?"+query)
		if w.Code != 400 || !strings.HasPrefix(w.Body.String(), "Failed to deserialize query string:") {
			t.Errorf("%s: %d %s", query, w.Code, w.Body.String())
		}
	}
	if w := f.req(t, "alice", "GET", "/api/v1/product/stories/ours/events?section=a&section=b"); w.Code != 400 || !strings.Contains(w.Body.String(), "duplicate field `section`") {
		t.Fatal(w.Code, w.Body.String())
	}
}
