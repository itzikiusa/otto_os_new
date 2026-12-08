package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/issues"
	"otto/internal/productrepo"
)

// Actual application/shared repositories and HTTP policy, private owned peer,
// empty comment batch and an already closed real Orchestrator: no CLI/process.
func TestIntegratedProductWatcherPollsMountedOptInStoryAndJoinsBeforeStore(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	ctx := context.Background()
	draft := productMountedDraft(t, f, token, ws)
	f.app.database.orchestrator.runner.Close()
	var refresh, comments atomic.Int32
	observed := make(chan struct{}, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			t.Error("captured synthetic account auth absent")
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/comment") {
			comments.Add(1)
			w.Write([]byte(`{"total":0,"comments":[]}`))
			select {
			case observed <- struct{}{}:
			default:
			}
			return
		}
		refresh.Add(1)
		w.Write([]byte(`{"id":"10001","key":"PROJ-5","fields":{"summary":"Mounted watched source","status":{"name":"Open"},"issuetype":{"name":"Story"},"description":{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Actual captured source body"}]}]}}}`))
	}))
	defer peer.Close()
	account, e := issues.NewRepository(f.store).CreateAccount(ctx, issues.NewIssueAccount{UserID: draft.Story.CreatedBy, Provider: issues.Jira, Label: "Private mounted watcher", BaseURL: peer.URL, TokenRef: "mounted-watch-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.options.Secrets.Put(account.TokenRef, "synthetic-private-only"); e != nil {
		t.Fatal(e)
	}
	story, e := f.app.product.repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: ws, SourceKind: "jira", AccountID: account.ID, SourceKey: "PROJ-5", Title: "Actual watcher story", Stage: "draft", TreeKind: "story", CreatedBy: draft.Story.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/stories/" + story.ID
	status(t, call(t, f.app.handler, "PATCH", path, `{"watch_enabled":true,"watch_cadence_min":5}`, "", nil), 401)
	before, e := f.app.product.repo.GetStory(ctx, story.ID)
	if e != nil || before.WatchEnabled {
		t.Fatal(before, e)
	}
	status(t, call(t, f.app.handler, "PATCH", path, `{"watch_enabled":true,"watch_cadence_min":5}`, token, nil), 200)
	selected, e := f.app.product.repo.GetStory(ctx, story.ID)
	if e != nil || !selected.WatchEnabled || selected.WatchCadenceMin != 5 {
		t.Fatal(selected, e)
	}
	if e = f.app.startBackground(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-observed:
	case <-time.After(2 * time.Second):
		t.Fatal("actual application did not poll captured watched story after mounted opt-in")
	}
	if refresh.Load() != 1 || comments.Load() != 1 {
		t.Fatal(refresh.Load(), comments.Load())
	}
	version, e := f.app.product.repo.LatestSourceVersion(ctx, story.ID)
	if e != nil || version == nil || !strings.Contains(version.BodyMD, "Actual captured source body") {
		t.Fatal(version, e)
	}
	f.app.Close()
	if _, e = f.store.Reader.ExecContext(ctx, "SELECT 1"); e != nil {
		t.Fatal("application closed borrowed selected Store", e)
	}
}
