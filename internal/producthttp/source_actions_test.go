package producthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/product"
	"otto/internal/productrepo"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSourceProductImportRefreshActualPeerAndAccountBeforeSecret(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/rest/api/3/issue/OWN-1" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		body := "first"
		if calls.Add(1) > 1 {
			body = "updated"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","key":"OWN-1","fields":{"summary":"Imported title","status":{"name":"Open"},"issuetype":{"name":"Story"},"assignee":null,"description":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"` + body + `"}]}]}}}`))
	}))
	defer peer.Close()
	ctx := context.Background()
	accounts := issues.NewRepository(f.store)
	account, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "alice", Provider: issues.Jira, Label: "Owned private", BaseURL: peer.URL, Email: "alice@example.invalid", TokenRef: "owned-source-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.credentials.Put("owned-source-token", "synthetic-test-token"); e != nil {
		t.Fatal(e)
	}
	foreign, e := accounts.CreateAccount(ctx, issues.NewIssueAccount{UserID: "bob", Provider: issues.Jira, Label: "Foreign private", BaseURL: peer.URL, TokenRef: "deliberately-absent"})
	if e != nil {
		t.Fatal(e)
	}
	route := "/api/v1/workspaces/ws/product/stories"
	raw := func(id string) string {
		b, _ := json.Marshal(map[string]any{"source_kind": "jira", "account_id": id, "source_key": "OWN-1", "watch_enabled": true})
		return string(b)
	}
	w := f.body(t, "alice", "POST", route, raw(foreign.ID), "application/json")
	if w.Code != 403 || calls.Load() != 0 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	w = f.body(t, "bob", "POST", route, raw(foreign.ID), "application/json")
	if w.Code != 403 || calls.Load() != 0 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	w = f.body(t, "alice", "POST", route, raw(account.ID), "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got product.ProductStoryDetail
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil {
		t.Fatal(e)
	}
	if got.Story.AccountID != account.ID || got.Story.Stage != "imported" || !got.Story.WatchEnabled || got.Source == nil || !strings.Contains(got.Source.BodyMD, "first") || got.Counts.Versions != 1 || calls.Load() != 1 {
		t.Fatal(got, calls.Load())
	}
	path := "/api/v1/product/stories/" + got.Story.ID + "/refresh"
	w = f.req(t, "alice", "POST", path)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = json.Unmarshal(w.Body.Bytes(), &got); e != nil || got.Counts.Versions != 2 || got.Source == nil || !strings.Contains(got.Source.BodyMD, "updated") || calls.Load() != 2 {
		t.Fatal(got, e, calls.Load())
	}
	story, e := f.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", SourceKey: "OWN-1", AccountID: foreign.ID, Title: "Foreign account", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	w = f.req(t, "alice", "POST", "/api/v1/product/stories/"+story.ID+"/refresh")
	if w.Code != 403 || calls.Load() != 2 {
		t.Fatal(w.Code, w.Body.String(), calls.Load())
	}
	w = f.body(t, "alice", "POST", "/api/v1/workspaces/other/product/stories", `{"source_kind":"jira"}`, "application/json")
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
}
