package producthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceProductFinalPublicationRoutesActualPeersAndAccountGate(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	var writes atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/rest/api/3/issue/OWN-1" {
			_, _ = w.Write([]byte(`{"fields":{"description":{"type":"doc","version":1,"content":[]}}}`))
			return
		}
		if r.Method == "PUT" && r.URL.Path == "/rest/api/3/issue/OWN-1" {
			writes.Add(1)
			w.WriteHeader(204)
			return
		}
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/property") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.Method == "POST" && r.URL.Path == "/rest/api/3/issue/OWN-1/comment" {
			writes.Add(1)
			_, _ = w.Write([]byte(`{"id":"comment"}`))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/wiki/rest/api/content" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var body struct{ Ancestors []struct{ ID string } }
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if len(body.Ancestors) != 1 || body.Ancestors[0].ID != "7" {
			t.Error(body)
		}
		writes.Add(1)
		_, _ = w.Write([]byte(`{"id":"tests-page","title":"Tests","space":{"key":"ENG"},"version":{"number":1},"_links":{"base":"https://confluence.example.invalid","webui":"/tests-page"}}`))
	}))
	defer peer.Close()
	ctx := context.Background()
	accounts := issues.NewRepository(f.store)
	account, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "alice", Provider: issues.Jira, Label: "Private final publication", BaseURL: peer.URL, TokenRef: "final-publish-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.credentials.Put("final-publish-token", "synthetic-token"); e != nil {
		t.Fatal(e)
	}
	story, e := f.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", AccountID: account.ID, SourceKey: "OWN-1", Title: "Human-reviewed story", URL: "https://jira.example.invalid/browse/OWN-1", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	version, e := f.repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "suggested", Title: "Reviewed version", BodyMD: "Human-approved exact body", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	versionPath := "/api/v1/product/versions/" + version.ID + "/publish"
	w := f.body(t, "bob", "POST", versionPath, `not-json`, "application/json")
	if w.Code != 403 || writes.Load() != 0 {
		t.Fatal(w.Code, w.Body.String(), writes.Load())
	}
	// Source version publication has no JSON extractor; an unused body is ignored.
	w = f.body(t, "alice", "POST", versionPath, `not-json`, "application/json")
	if w.Code != 200 || w.Body.String() != `{"url":"https://jira.example.invalid/browse/OWN-1","ref":"OWN-1"}` || writes.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), writes.Load())
	}
	run, e := f.repo.CreateTestcaseRun(ctx, story.ID, "alice")
	if e != nil {
		t.Fatal(e)
	}
	tc, e := f.repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: "Approved", StepsJSON: "[]"})
	if e != nil {
		t.Fatal(e)
	}
	approved := "approved"
	if _, e = f.repo.UpdateTestcase(ctx, tc.ID, productrepo.TestcasePatch{Status: &approved}); e != nil {
		t.Fatal(e)
	}
	testsPath := "/api/v1/product/testcase-runs/" + run.ID + "/publish"
	w = f.req(t, "alice", "POST", testsPath)
	if w.Code != 415 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", testsPath, `{"space_key":"ENG","parent_id":"7"}`, "application/json")
	if w.Code != 200 || w.Body.String() != `{"url":"https://confluence.example.invalid/tests-page"}` || writes.Load() != 3 {
		t.Fatal(w.Code, w.Body.String(), writes.Load())
	}
	foreign, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "bob", Provider: issues.Jira, Label: "Foreign missingsecret", BaseURL: peer.URL, TokenRef: "absent"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{AccountID: &foreign.ID}); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{versionPath, testsPath} {
		w = f.body(t, "alice", "POST", path, `{}`, "application/json")
		if w.Code != 403 || writes.Load() != 3 {
			t.Fatal(path, w.Code, w.Body.String(), writes.Load())
		}
	}
}
