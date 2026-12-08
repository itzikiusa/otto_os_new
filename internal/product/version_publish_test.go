package product

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/issues"
	"otto/internal/productrepo"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func boundPublicationFixture(t *testing.T, base, kind string) (*productrepo.Repository, *Service, productrepo.ProductStory, productrepo.ProductStoryVersion) {
	t.Helper()
	repo, svc := serviceFixture(t)
	t.Cleanup(func() {
		if e := svc.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	account, e := svc.issues.CreateAccount(context.Background(), issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, BaseURL: base, Label: "Owned source publication", TokenRef: "source-publish-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = svc.secrets.Put("source-publish-token", "synthetic-test-token"); e != nil {
		t.Fatal(e)
	}
	key := "OWN-1"
	if kind == "confluence" {
		key = "42"
	}
	story, e := repo.CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: "ws", SourceKind: kind, AccountID: account.ID, SourceKey: key, Title: "Story title", URL: base + "/human-story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	version, e := repo.AddVersion(context.Background(), productrepo.NewVersion{StoryID: story.ID, Kind: "suggested", Title: "Approved version", BodyMD: "New body", ChangeNotes: ptr("Exact changes"), CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	return repo, svc, story, version
}
func TestPublishVersionDetachedRequestAndCloseRetainRemoteThenLocalCommit(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/rest/api/3/issue/OWN-1" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(issueJSON("Old body")))
			return
		}
		if r.Method != "PUT" || r.URL.Path != "/rest/api/3/issue/OWN-1" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		body, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
		}
		if !strings.Contains(string(body), "New body") {
			t.Error(string(body))
		}
		close(entered)
		<-release
		w.WriteHeader(204)
	}))
	defer peer.Close()
	defer unblock()
	repo, svc, story, version := boundPublicationFixture(t, peer.URL, "jira")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, e := svc.PublishVersion(ctx, version.ID, "root"); done <- e }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("remote update did not begin")
	}
	cancel()
	if e := <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	capctx, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	if e := svc.Close(capctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("lost accepted publication owner", e)
	}
	unblock()
	if e := svc.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	versions, e := repo.ListVersions(context.Background(), story.ID)
	if e != nil || len(versions) != 2 || versions[0].Kind != "published" {
		t.Fatal(versions, e)
	}
	published, e := repo.GetVersion(context.Background(), versions[0].ID)
	if e != nil || published.BodyMD != "New body" || published.Title != version.Title || published.ChangeNotes == nil || *published.ChangeNotes != "Exact changes" || published.CreatedBy != "root" {
		t.Fatal(published, e)
	}
	events, e := repo.ListEvents(context.Background(), story.ID, ptr("publish"))
	if e != nil || len(events) != 1 || events[0].Kind != "published" || events[0].Summary != "Published version 'Approved version' to jira OWN-1" {
		t.Fatal(events, e)
	}
}
func TestPublishVersionConfluenceConflictLossyRefusalAndProducedVersion(t *testing.T) {
	var current atomic.Int64
	current.Store(3)
	var puts atomic.Int32
	var storage atomic.Value
	storage.Store("<p>Old</p>")
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wiki/rest/api/content/42" {
			t.Error(r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if r.Method == "PUT" {
			var body struct {
				Title   string
				Version struct{ Number int64 }
			}
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Error(e)
			}
			if body.Title != "Live page" || body.Version.Number != current.Load()+1 {
				t.Error(body)
			}
			puts.Add(1)
			current.Add(1)
		} else if r.Method != "GET" {
			t.Error(r.Method)
			w.WriteHeader(405)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "42", "title": "Live page", "space": map[string]string{"key": "ENG"}, "version": map[string]int64{"number": current.Load()}, "body": map[string]any{"storage": map[string]any{"value": storage.Load()}}})
	}))
	defer peer.Close()
	repo, svc, story, version := boundPublicationFixture(t, peer.URL, "confluence")
	ctx := context.Background()
	if _, e := repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "source", Title: "Source", RawJSON: ptr(`{"version":2}`), CreatedBy: "owner"}); e != nil {
		t.Fatal(e)
	}
	if _, _, e := svc.PublishVersion(ctx, version.ID, "owner"); e == nil || !strings.Contains(e.Error(), "version 2 → 3") || puts.Load() != 0 {
		t.Fatal(e, puts.Load())
	}
	current.Store(2)
	storage.Store(`<ac:structured-macro ac:name="toc"/>`)
	if _, _, e := svc.PublishVersion(ctx, version.ID, "owner"); e == nil || !strings.Contains(e.Error(), "publishing would remove content Otto can't round-trip") || puts.Load() != 0 {
		t.Fatal(e, puts.Load())
	}
	storage.Store("<p>Old</p>")
	url, ref, e := svc.PublishVersion(ctx, version.ID, "owner")
	if e != nil || url != story.URL || ref != "42" || puts.Load() != 1 {
		t.Fatal(url, ref, e, puts.Load())
	}
	produced, e := repo.SyncedPageVersion(ctx, story.ID)
	if e != nil || produced == nil || *produced != 3 {
		t.Fatal(produced, e)
	}
}
