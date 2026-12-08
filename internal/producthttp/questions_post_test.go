package producthttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"sync/atomic"
	"testing"
)

func TestSourceProductQuestionPostHTTPActualPeerAndBoundCredentialGate(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/rest/api/3/issue/OWN-1/comment" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"posted-1"}`))
	}))
	defer peer.Close()
	ctx := context.Background()
	accounts := issues.NewRepository(f.store)
	account, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "alice", Provider: issues.Jira, Label: "Private", BaseURL: peer.URL, TokenRef: "private-post-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.credentials.Put("private-post-token", "synthetic-token"); e != nil {
		t.Fatal(e)
	}
	story, e := f.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", SourceKey: "OWN-1", AccountID: account.ID, Title: "Question posting", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	q, e := f.repo.CreateQuestion(ctx, productrepo.NewQuestion{StoryID: story.ID, Text: "Ready?", Category: "scope", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/stories/" + story.ID + "/questions/post"
	w := f.body(t, "alice", "POST", path, `{"ids":[]}`, "application/json")
	if w.Code != 200 || w.Body.String() != `{"posted":[]}` || calls.Load() != 0 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	w = f.body(t, "alice", "POST", path, `{"ids":["`+q.ID+`"],"format":"ignored-source-format"}`, "application/json")
	if w.Code != 200 || w.Body.String() != `{"posted":[{"id":"`+q.ID+`","ref":"posted-1","url":null}]}` || calls.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	actual, e := f.repo.GetQuestion(ctx, q.ID)
	if e != nil || actual.Status != "posted" || actual.PostedRef == nil || *actual.PostedRef != "posted-1" {
		t.Fatal(actual, e)
	}
	foreign, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "bob", Provider: issues.Jira, Label: "Foreign", BaseURL: peer.URL, TokenRef: "absent-secret"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{AccountID: &foreign.ID}); e != nil {
		t.Fatal(e)
	}
	w = f.body(t, "alice", "POST", path, `{"ids":[]}`, "application/json")
	if w.Code != 403 || calls.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	w = f.body(t, "bob", "POST", path, `{"ids":["`+q.ID+`"]}`, "application/json")
	if w.Code != 403 || calls.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	w = f.body(t, "alice", "POST", path, `{"ids":null}`, "application/json")
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}
