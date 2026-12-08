package product

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/productrepo"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublishTestcasesSerializesCreateAndReusesStoryPageForRegeneratedRun(t *testing.T) {
	var creates, updates, comments atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" && r.URL.Path == "/rest/api/3/issue/OWN-1/comment" {
			comments.Add(1)
			w.WriteHeader(503)
			return
		}
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/property") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.Method == "POST" && r.URL.Path == "/wiki/rest/api/content" {
			creates.Add(1)
		} else if r.Method == "PUT" && r.URL.Path == "/wiki/rest/api/content/page-1" {
			updates.Add(1)
		} else if r.Method != "GET" || r.URL.Path != "/wiki/rest/api/content/page-1" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Method != "GET" {
			var body struct {
				Title string
				Body  struct{ Storage struct{ Value string } }
			}
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Error(e)
			}
			if body.Title != "Test Cases — Story title" || !strings.Contains(body.Body.Storage.Value, "Approved case") || strings.Contains(body.Body.Storage.Value, "Draft case") {
				t.Error(body)
			}
		}
		_, _ = w.Write([]byte(`{"id":"page-1","title":"Test Cases — Story title","space":{"key":"ENG"},"version":{"number":2},"body":{"storage":{"value":"old"}},"_links":{"base":"https://confluence.example.invalid","webui":"/pages/page-1"}}`))
	}))
	defer peer.Close()
	repo, svc, story, _ := boundPublicationFixture(t, peer.URL, "jira")
	ctx := context.Background()
	run, e := repo.CreateTestcaseRun(ctx, story.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	approved, e := repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: "Approved case", Category: "happy", Priority: "high", StepsJSON: `{"steps":["Do it"],"expected":"Done"}`})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: "Draft case", Category: "edge", StepsJSON: "[]"}); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.PublishTestcases(ctx, run.ID, "owner", ptr("ENG"), nil); e == nil || !strings.Contains(e.Error(), "no approved test cases to publish") || creates.Load() != 0 {
		t.Fatal(e, creates.Load())
	}
	if _, e = repo.UpdateTestcase(ctx, approved.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.PublishTestcases(ctx, run.ID, "owner", nil, nil); e == nil || !strings.Contains(e.Error(), "space_key required") || creates.Load() != 0 {
		t.Fatal(e, creates.Load())
	}
	finished := make(chan error, 2)
	for range 2 {
		go func() { _, e := svc.PublishTestcases(ctx, run.ID, "owner", ptr("ENG"), nil); finished <- e }()
	}
	for range 2 {
		if e = <-finished; e != nil {
			t.Fatal(e)
		}
	}
	if creates.Load() != 1 || updates.Load() != 1 || comments.Load() != 2 {
		t.Fatal(creates.Load(), updates.Load(), comments.Load())
	}
	actual, e := repo.GetTestcaseRun(ctx, run.ID)
	if e != nil || actual.Status != "published" || actual.ConfluencePageID == nil || *actual.ConfluencePageID != "page-1" || actual.ConfluenceURL == nil {
		t.Fatal(actual, e)
	}
	cached, e := repo.GetStory(ctx, story.ID)
	if e != nil || cached.ConfluenceTestsPageID == nil || *cached.ConfluenceTestsPageID != "page-1" || cached.ConfluenceTestsURL == nil {
		t.Fatal(cached, e)
	}
	newer, e := repo.CreateTestcaseRun(ctx, story.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	item, e := repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: newer.ID, StoryID: story.ID, Title: "Approved case", Category: "happy", StepsJSON: "[]"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateTestcase(ctx, item.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	if _, e = svc.PublishTestcases(ctx, newer.ID, "owner", ptr("ENG"), nil); e != nil {
		t.Fatal(e)
	}
	if creates.Load() != 1 || updates.Load() != 2 {
		t.Fatal(creates.Load(), updates.Load())
	}
	events, e := repo.ListEvents(ctx, story.ID, ptr("publish"))
	if e != nil || len(events) != 3 || events[0].Kind != "tests_published" {
		t.Fatal(events, e)
	}
}
func TestPublishTestcasesDroppedCreateStillPersistsRunAndStoryBeforeClose(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/property") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/wiki/rest/api/content" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"id":"durable-page","title":"T","space":{"key":"ENG"},"version":{"number":1}}`))
	}))
	defer peer.Close()
	defer unblock()
	repo, svc, story, _ := boundPublicationFixture(t, peer.URL, "confluence")
	ctx := context.Background()
	run, e := repo.CreateTestcaseRun(ctx, story.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	tc, e := repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: "Approved", StepsJSON: "[]"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateTestcase(ctx, tc.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	caller, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := svc.PublishTestcases(caller, run.ID, "owner", ptr("ENG"), nil); done <- e }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("page create not reached")
	}
	cancel()
	if e = <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	capctx, stop := context.WithTimeout(ctx, 10*time.Millisecond)
	defer stop()
	if e = svc.Close(capctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	unblock()
	if e = svc.Close(ctx); e != nil {
		t.Fatal(e)
	}
	got, e := repo.GetTestcaseRun(ctx, run.ID)
	if e != nil || got.Status != "published" || got.ConfluencePageID == nil || *got.ConfluencePageID != "durable-page" {
		t.Fatal(got, e)
	}
	actual, e := repo.GetStory(ctx, story.ID)
	if e != nil || actual.ConfluenceTestsPageID == nil || *actual.ConfluenceTestsPageID != "durable-page" {
		t.Fatal(actual, e)
	}
}

func TestPublishTestcasesConfluenceInfersSpaceAndFallsBackFromUnreadableStoryCache(t *testing.T) {
	var sourceReads, cachedReads, creates atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "GET" && r.URL.Path == "/wiki/rest/api/content/42" {
			sourceReads.Add(1)
			_, _ = w.Write([]byte(`{"id":"42","space":{"key":"ENG"},"version":{"number":1}}`))
			return
		}
		if r.Method == "GET" && r.URL.Path == "/wiki/rest/api/content/unreadable" {
			cachedReads.Add(1)
			w.WriteHeader(503)
			return
		}
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/property") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		if r.Method != "POST" || r.URL.Path != "/wiki/rest/api/content" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var body struct {
			Space     struct{ Key string }
			Ancestors []struct{ ID string }
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if body.Space.Key != "ENG" || len(body.Ancestors) != 1 || body.Ancestors[0].ID != "parent" {
			t.Error(body)
		}
		creates.Add(1)
		_, _ = w.Write([]byte(`{"id":"replacement","space":{"key":"ENG"},"version":{"number":1}}`))
	}))
	defer peer.Close()
	repo, svc, story, _ := boundPublicationFixture(t, peer.URL, "confluence")
	ctx := context.Background()
	if _, e := repo.UpdateStory(ctx, story.ID, productrepo.StoryPatch{ConfluenceTestsPageID: ptr(ptr("unreadable"))}); e != nil {
		t.Fatal(e)
	}
	run, e := repo.CreateTestcaseRun(ctx, story.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	item, e := repo.AddTestcase(ctx, productrepo.NewTestcase{RunID: run.ID, StoryID: story.ID, Title: "Approved", StepsJSON: "[]"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.UpdateTestcase(ctx, item.ID, productrepo.TestcasePatch{Status: ptr("approved")}); e != nil {
		t.Fatal(e)
	}
	url, e := svc.PublishTestcases(ctx, run.ID, "owner", nil, ptr("parent"))
	if e != nil || !strings.HasSuffix(url, "/replacement") || creates.Load() != 1 || sourceReads.Load() != 1 || cachedReads.Load() != 1 {
		t.Fatal(url, e, creates.Load(), sourceReads.Load(), cachedReads.Load())
	}
	updated, e := repo.GetStory(ctx, story.ID)
	if e != nil || updated.ConfluenceTestsPageID == nil || *updated.ConfluenceTestsPageID != "replacement" {
		t.Fatal(updated, e)
	}
}
