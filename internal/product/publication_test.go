package product

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func publicationFixture(t *testing.T, base string) (*productrepo.Repository, *Service, ProductStoryDetail, PublishAsStoryRequest) {
	t.Helper()
	repo, s := serviceFixture(t)
	t.Cleanup(func() {
		if e := s.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	a, e := s.issues.CreateAccount(context.Background(), issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Owned publication peer", BaseURL: base, TokenRef: "publication-owned-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.secrets.Put("publication-owned-token", "owned-token"); e != nil {
		t.Fatal(e)
	}
	detail, e := s.CreateDraft(context.Background(), "ws", "owner", ptr("My Draft Feature"))
	if e != nil {
		t.Fatal(e)
	}
	_, _, reviewed, e := s.PublicationSnapshot(context.Background(), detail.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	return repo, s, detail, PublishAsStoryRequest{AccountID: a.ID, ProjectKey: "NEW", IssueType: "Story", ReviewedContent: &reviewed}
}
func issueCreatePeer(t *testing.T, entered chan<- struct{}, release <-chan struct{}, count *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/rest/api/3/issue" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		count.Add(1)
		if entered != nil {
			entered <- struct{}{}
		}
		if release != nil {
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"10099","key":"NEW-1","self":"/rest/api/3/issue/10099"}`))
	}))
}
func TestSourcePublishAsStoryRebindsDraftStoryToJira(t *testing.T) {
	var count atomic.Int32
	peer := issueCreatePeer(t, nil, nil, &count)
	defer peer.Close()
	repo, s, d, req := publicationFixture(t, peer.URL)
	if d.Story.SourceKind != "draft" {
		t.Fatal(d)
	}
	result, e := s.PublishAsStory(context.Background(), d.Story.ID, req, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if result.Story.ID != d.Story.ID {
		t.Fatal(result)
	}
	if result.Story.SourceKind != "jira" {
		t.Fatal(result)
	}
	if result.Story.SourceKey != "NEW-1" {
		t.Fatal(result)
	}
	if result.Story.Stage != "refined" {
		t.Fatal(result)
	}
	if result.Story.IssueType == nil || *result.Story.IssueType != "Story" {
		t.Fatal(result)
	}
	events, e := repo.ListEvents(context.Background(), d.Story.ID, ptr("publish"))
	if e != nil {
		t.Fatal(e)
	}
	if len(events) != 1 {
		t.Fatal(events)
	}
	if events[0].Kind != "published_story" {
		t.Fatal(events)
	}
}
func TestSourcePublishAsStoryDroppedMidCreateStillRecordsBinding(t *testing.T) {
	var count atomic.Int32
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := issueCreatePeer(t, entered, release, &count)
	defer peer.Close()
	defer unblock()
	repo, s, d, req := publicationFixture(t, peer.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	returned := make(chan error, 1)
	go func() { _, e := s.PublishAsStory(ctx, d.Story.ID, req, "owner"); returned <- e }()
	<-entered
	if e := <-returned; !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("request not abandoned mid-create", e)
	}
	unblock()
	if e := s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	story, e := repo.GetStory(context.Background(), d.Story.ID)
	if e != nil {
		t.Fatal(e)
	}
	if story.SourceKind != "jira" {
		t.Fatal("binding not recorded after drop", story)
	}
	if story.SourceKey != "NEW-1" {
		t.Fatal(story)
	}
}
func TestSourcePublishAsStoryDoubleSubmitCreatesOneIssue(t *testing.T) {
	var count atomic.Int32
	peer := issueCreatePeer(t, nil, nil, &count)
	defer peer.Close()
	_, s, d, req := publicationFixture(t, peer.URL)
	results := make(chan error, 2)
	for range 2 {
		go func() { _, e := s.PublishAsStory(context.Background(), d.Story.ID, req, "owner"); results <- e }()
	}
	a, b := <-results, <-results
	successes := 0
	for _, e := range []error{a, b} {
		if e == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("exactly one succeeds: %v / %v", a, b)
	}
	refused := a
	if refused == nil {
		refused = b
	}
	var ce core.Error
	if !errors.As(refused, &ce) || ce.Kind != core.Conflict {
		t.Fatal(refused)
	}
	if count.Load() != 1 {
		t.Fatal("duplicate remote create", count.Load())
	}
}
func TestPublicationCloseRetainsAcceptedOwnerAndDoesNotCancelCommitWork(t *testing.T) {
	var count atomic.Int32
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := issueCreatePeer(t, entered, release, &count)
	defer peer.Close()
	defer unblock()
	repo, s, d, req := publicationFixture(t, peer.URL)
	returned := make(chan error, 1)
	go func() { _, e := s.PublishAsStory(context.Background(), d.Story.ID, req, "owner"); returned <- e }()
	<-entered
	cap, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if e := s.Close(cap); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
	if _, e := s.PublishAsStory(context.Background(), d.Story.ID, req, "owner"); e == nil {
		t.Fatal("closing service admitted another publication")
	}
	unblock()
	if e := <-returned; e != nil {
		t.Fatal("Close canceled accepted commit", e)
	}
	if e := s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	row, e := repo.GetStory(context.Background(), d.Story.ID)
	if e != nil || row.SourceKind != "jira" || count.Load() != 1 {
		t.Fatal(row, e, count.Load())
	}
}
func TestPublishAsRFCUsesActualStorageAndRebindsAfterRecordingVersionEvent(t *testing.T) {
	var requests atomic.Int32
	sent := make(chan map[string]any, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wiki/rest/api/content" {
			requests.Add(1)
			var v map[string]any
			if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
				t.Error(e)
			}
			sent <- v
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":"42","title":"Published RFC","_links":{"webui":"/spaces/TEAM/pages/42"}}`))
			return
		}
		if r.URL.Path == "/wiki/rest/api/content/42/property" {
			w.WriteHeader(201)
			return
		}
		t.Error(r.URL.Path)
		w.WriteHeader(404)
	}))
	defer peer.Close()
	repo, s, d, jira := publicationFixture(t, peer.URL)
	result, e := s.PublishAsRFC(context.Background(), d.Story.ID, PublishAsRFCRequest{AccountID: jira.AccountID, SpaceKey: "TEAM", ParentID: ptr("parent"), Title: ptr("Published RFC"), ReviewedContent: jira.ReviewedContent, ReviewedAccountURL: &peer.URL}, "owner")
	if e != nil {
		t.Fatal(e)
	}
	if result.Story.ID != d.Story.ID || result.Story.SourceKind != "confluence" || result.Story.SourceKey != "42" || result.Story.Title != "Published RFC" || result.Story.Stage != "refined" || requests.Load() != 1 {
		t.Fatal(result, requests.Load())
	}
	payload := <-sent
	if payload["title"] != "Published RFC" || payload["space"].(map[string]any)["key"] != "TEAM" || payload["ancestors"].([]any)[0].(map[string]any)["id"] != "parent" {
		t.Fatal(payload)
	}
	version, e := repo.LatestVersionOfKind(context.Background(), d.Story.ID, "published")
	if e != nil || version == nil || version.CreatedBy != "owner" || version.BodyMD != d.Source.BodyMD {
		t.Fatal(version, e)
	}
	events, e := repo.ListEvents(context.Background(), d.Story.ID, ptr("publish"))
	if e != nil || len(events) != 1 || events[0].Kind != "published_rfc" {
		t.Fatal(events, e)
	}
}

func TestPublicationRequestSerdeDefaultsAndPositionalReviewedContent(t *testing.T) {
	var req PublishAsStoryRequest
	if e := json.Unmarshal([]byte(`[null,[null,"hash","T","draft",""],"a","P","Story"]`), &req); e != nil || req.AccountID != "a" || req.ReviewedContent == nil || req.ReviewedContent.BodySHA256 != "hash" || req.ReviewedContent.VersionID != nil {
		t.Fatal(req, e)
	}
	if e := json.Unmarshal([]byte(`{"account_id":"a","project_key":"P","issue_type":"Story","ignored":1e400}`), &req); e != nil || req.ReviewedContent != nil || req.ReviewedAccountURL != nil {
		t.Fatal(req, e)
	}
	if e := json.Unmarshal([]byte(`{"account_id":"a","project_key":"P"}`), &req); e == nil {
		t.Fatal("missing issue_type accepted")
	}
	if e := json.Unmarshal([]byte(`{"account_id":1,"project_key":"P","issue_type":"Story"}`), &req); e == nil {
		t.Fatal("coerced account id")
	}
}

func TestPublicationValueParserCollapsesDuplicatesAndRejectsIgnoredInvalidValue(t *testing.T) {
	raw := []byte(`{"account_id":"a","account_id":"b","project_key":"P","issue_type":"Story"}`)
	var typed PublishAsStoryRequest
	if e := json.Unmarshal(raw, &typed); e == nil {
		t.Fatal("raw duplicate field accepted")
	}
	value, e := ParsePublishAsStoryRequest(raw)
	if e != nil || value.AccountID != "b" {
		t.Fatal(value, e)
	}
	if _, e = ParsePublishAsStoryRequest([]byte(`{"account_id":"a","project_key":"P","issue_type":"Story","ignored":1e400}`)); e == nil {
		t.Fatal("Value accepted ignored overflow")
	}
	rfc, e := ParsePublishAsRFCRequest([]byte(`[null,null,"a","TEAM",null,null]`))
	if e != nil || rfc.SpaceKey != "TEAM" || rfc.ParentID != nil || rfc.Title != nil {
		t.Fatal(rfc, e)
	}
}

func TestPublicationRefusesChangedDestinationBeforeAnyRemoteRequest(t *testing.T) {
	var count atomic.Int32
	peer := issueCreatePeer(t, nil, nil, &count)
	defer peer.Close()
	_, s, d, req := publicationFixture(t, peer.URL)
	req.ReviewedAccountURL = ptr(peer.URL + "/different-destination")
	_, e := s.PublishAsStory(context.Background(), d.Story.ID, req, "owner")
	var ce core.Error
	if !errors.As(e, &ce) || ce.Kind != core.Conflict || ce.Detail != "The reviewed account destination changed. Create and review a new publication preview." || count.Load() != 0 {
		t.Fatal(e, count.Load())
	}
}
func TestPublicationQueuedRequestClonesReviewedIdentityBeforeCallerAbandons(t *testing.T) {
	var count atomic.Int32
	entered, release := make(chan struct{}, 2), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := issueCreatePeer(t, entered, release, &count)
	defer peer.Close()
	defer unblock()
	_, s, d, req := publicationFixture(t, peer.URL)
	first := make(chan error, 1)
	go func() { _, e := s.PublishAsStory(context.Background(), d.Story.ID, req, "owner"); first <- e }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first remote create never started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	second := make(chan error, 1)
	go func() { _, e := s.PublishAsStory(ctx, d.Story.ID, req, "owner"); second <- e }()
	deadline := time.After(2 * time.Second)
	for {
		s.publications.mu.Lock()
		active := s.publications.active
		s.publications.mu.Unlock()
		if active == 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("second publication never admitted")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if e := <-second; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// Mimic the caller changing its DTO to the future rebound identity. The
	// accepted queued task must keep its deep-owned old review and be refused.
	req.ReviewedContent.SourceKind = "jira"
	req.ReviewedContent.URL = peer.URL + "/browse/NEW-1"
	unblock()
	if e := <-first; e != nil {
		t.Fatal(e)
	}
	if e := s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if count.Load() != 1 {
		t.Fatal("queued request observed caller mutation", count.Load())
	}
}

func TestPublicationOwnedMethodJoinsThisCommitAfterCallerCancellation(t *testing.T) {
	var count atomic.Int32
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := issueCreatePeer(t, entered, release, &count)
	defer peer.Close()
	defer unblock()
	repo, s, d, req := publicationFixture(t, peer.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan error, 1)
	go func() { _, e := s.PublishAsStoryOwned(ctx, d.Story.ID, req, "owner"); returned <- e }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("owned remote create never started")
	}
	cancel()
	select {
	case e := <-returned:
		t.Fatal("owned publication returned before commit joined", e)
	case <-time.After(10 * time.Millisecond):
	}
	unblock()
	if e := <-returned; e != nil {
		t.Fatal(e)
	}
	story, e := repo.GetStory(context.Background(), d.Story.ID)
	if e != nil || story.SourceKind != "jira" || count.Load() != 1 {
		t.Fatal(story, e, count.Load())
	}
}

func TestPublicationConvertsRFCToNewJiraStoryAndKeepsBestEffortCrossLink(t *testing.T) {
	for _, failComment := range []bool{false, true} {
		t.Run(fmt.Sprint(failComment), func(t *testing.T) {
			var creates, comments atomic.Int32
			sent := make(chan map[string]any, 2)
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
					t.Error(e)
				}
				sent <- body
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/rest/api/3/issue":
					creates.Add(1)
					w.WriteHeader(201)
					_, _ = w.Write([]byte(`{"id":"10099","key":"NEW-1","self":"/rest/api/3/issue/10099"}`))
				case "/wiki/rest/api/content":
					comments.Add(1)
					if failComment {
						w.WriteHeader(500)
						_, _ = w.Write([]byte(`{"message":"owned comment failure"}`))
					} else {
						w.WriteHeader(201)
						_, _ = w.Write([]byte(`{"id":"c1"}`))
					}
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer peer.Close()
			repo, s, d, req := publicationFixture(t, peer.URL)
			ctx := context.Background()
			kind, key, reference, cwd := "confluence", "source-page", peer.URL+"/wiki/spaces/TEAM/pages/source-page", "/owned-original-cwd"
			if _, e := repo.UpdateStory(ctx, d.Story.ID, productrepo.StoryPatch{SourceKind: &kind, SourceKey: &key, URL: &reference, CWD: ptr(&cwd)}); e != nil {
				t.Fatal(e)
			}
			_, body, reviewed, e := s.PublicationSnapshot(ctx, d.Story.ID)
			if e != nil {
				t.Fatal(e)
			}
			req.ReviewedContent = &reviewed
			result, e := s.PublishAsStory(ctx, d.Story.ID, req, "owner")
			if e != nil {
				t.Fatal(e)
			}
			if result.Story.ID == d.Story.ID || result.Story.SourceKind != "jira" || result.Story.Stage != "imported" || result.Story.CWD == nil || *result.Story.CWD != cwd || result.Story.ParentID != nil || result.Story.TreeKind != "story" || result.Story.Folder != "" || creates.Load() != 1 || comments.Load() != 1 {
				t.Fatal(result, creates.Load(), comments.Load())
			}
			version, e := repo.LatestSourceVersion(ctx, result.Story.ID)
			if e != nil || version == nil || version.BodyMD != body || version.CreatedBy != "owner" {
				t.Fatal(version, e)
			}
			original, e := repo.GetStory(ctx, d.Story.ID)
			if e != nil || original.SourceKind != "confluence" || original.SourceKey != "source-page" {
				t.Fatal(original, e)
			}
			oldEvents, e := repo.ListEvents(ctx, d.Story.ID, ptr("publish"))
			if e != nil || len(oldEvents) != 1 || oldEvents[0].Kind != "converted_to_story" || oldEvents[0].MetaJSON == nil || !strings.Contains(*oldEvents[0].MetaJSON, result.Story.ID) {
				t.Fatal(oldEvents, e)
			}
			newEvents, e := repo.ListEvents(ctx, result.Story.ID, ptr("source"))
			if e != nil || len(newEvents) != 1 || newEvents[0].Kind != "imported_from_rfc" || newEvents[0].MetaJSON == nil || !strings.Contains(*newEvents[0].MetaJSON, d.Story.ID) {
				t.Fatal(newEvents, e)
			}
			issue, comment := <-sent, <-sent
			serialized, _ := json.Marshal(issue)
			if !strings.Contains(string(serialized), reference) || comment["container"].(map[string]any)["id"] != "source-page" {
				t.Fatal(issue, comment)
			}
		})
	}
}
