package product

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/events"
	"otto/internal/issues"
	"otto/internal/productrepo"
)

type recordWatchClock struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (c *recordWatchClock) Now() time.Time { return time.Now() }
func (c *recordWatchClock) Sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.delays = append(c.delays, d)
	c.mu.Unlock()
	return ctx.Err()
}
func (c *recordWatchClock) Delays() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration{}, c.delays...)
}
func seedWatcherStory(t *testing.T, w *Watcher, url string) productrepo.ProductStory {
	t.Helper()
	ctx := context.Background()
	a, e := w.options.Product.issues.CreateAccount(ctx, issues.NewIssueAccount{UserID: "owner", Provider: issues.Jira, Label: "Private watcher", BaseURL: url, TokenRef: "private-watch-token"})
	if e != nil {
		t.Fatal(e)
	}
	if e = w.options.Product.secrets.Put(a.TokenRef, "synthetic-private-only"); e != nil {
		t.Fatal(e)
	}
	s, e := w.options.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", AccountID: a.ID, SourceKey: "PROJ-5", Title: "Watcher", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func nextWatcherNotice(t *testing.T, s *events.Subscription) events.Notice {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		v, e := s.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if notice, ok := v.(events.Notice); ok {
			return notice
		}
	}
}
func TestWatcherPollUsesActualCapturedAccountRefreshAndUntrustedClosedRunner(t *testing.T) {
	w, o := privateWatcherFixture(t)
	var refresh, comments atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			t.Error("synthetic account not used")
		}
		out.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/comment") {
			comments.Add(1)
			json.NewEncoder(out).Encode(map[string]any{"total": 1, "comments": []any{map[string]any{"id": "comment-1", "created": "2026-10-24T12:00:00Z", "author": map[string]any{"displayName": "PO"}, "body": map[string]any{"type": "doc", "version": 1, "content": []any{map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Third-party question answer"}}}}}}}})
			return
		}
		refresh.Add(1)
		out.WriteHeader(502)
		out.Write([]byte("private source refresh unavailable"))
	}))
	defer server.Close()
	story := seedWatcherStory(t, w, server.URL)
	clock := &recordWatchClock{}
	w.clock = clock
	sub := o.Events.Subscribe()
	defer sub.Close()
	e := w.pollStory(context.Background(), story)
	if e == nil || !strings.Contains(e.Error(), "runner is closed") {
		t.Fatal("did not use actual closed untrusted runner", e)
	}
	if refresh.Load() != 1 || comments.Load() != 1 {
		t.Fatal(refresh.Load(), comments.Load())
	}
	if !reflect.DeepEqual(clock.Delays(), []time.Duration{2 * time.Second, 4 * time.Second}) {
		t.Fatal(clock.Delays())
	}
	after, e := o.Repository.GetStory(context.Background(), story.ID)
	if e != nil || after.WatchCursor != nil {
		t.Fatal(after, e)
	}
	rows, e := o.Repository.ListEvents(context.Background(), story.ID, ptr("watch"))
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	notice := nextWatcherNotice(t, sub)
	if notice.Level != "warn" || notice.Title != "Story PROJ-5: reconciliation delayed" || notice.Body != "New comments will be retried on the next poll." {
		t.Fatal(notice)
	}
	home, root := o.Orchestrator.UntrustedTrustTarget()
	raw, e := os.ReadFile(filepath.Join(home, ".claude.json"))
	if e != nil || !strings.Contains(string(raw), root) {
		t.Fatal("actual private scratch parent not pretrusted", string(raw), e)
	}
}
func TestWatcherPollNoCommentsRefreshesWithoutAllocatingUntrustedScratch(t *testing.T) {
	w, o := privateWatcherFixture(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		out.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/comment") {
			out.Write([]byte(`{"comments":[],"total":0}`))
			return
		}
		out.Write([]byte(issueJSON("captured refresh")))
	}))
	defer server.Close()
	story := seedWatcherStory(t, w, server.URL)
	if e := w.pollStory(context.Background(), story); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	_, root := o.Orchestrator.UntrustedTrustTarget()
	if _, e := os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("empty comments created runner scratch", e)
	}
	versions, e := o.Repository.ListVersions(context.Background(), story.ID)
	if e != nil || len(versions) != 1 {
		t.Fatal(versions, e)
	}
}
func TestWatcherPollAccountFailureEmitsSourceWarningWithoutRunner(t *testing.T) {
	w, o := privateWatcherFixture(t)
	sub := o.Events.Subscribe()
	defer sub.Close()
	s, e := o.Repository.CreateStory(context.Background(), productrepo.NewStory{WorkspaceID: "ws", SourceKind: "jira", AccountID: "missing", SourceKey: "PROJ-5", Title: "Missing account", Stage: "draft", TreeKind: "story", CreatedBy: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	if e = w.pollStory(context.Background(), s); e == nil {
		t.Fatal("missing account succeeded")
	}
	notice := nextWatcherNotice(t, sub)
	if notice.Level != "warn" || notice.Title != "Story PROJ-5: comments could not be synchronized" || !strings.Contains(notice.Body, "issue account") {
		t.Fatal(notice)
	}
	_, root := o.Orchestrator.UntrustedTrustTarget()
	if _, e = os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("failure entered runner", e)
	}
}

func TestWatcherPollKeepsCapturedAccountWhenRefreshChangesPersistedAccount(t *testing.T) {
	w, o := privateWatcherFixture(t)
	var replacementCalls, capturedComments atomic.Int32
	replacement := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		replacementCalls.Add(1)
		out.Write([]byte(`{"comments":[],"total":0}`))
	}))
	defer replacement.Close()
	var accountID string
	captured := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		out.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/comment") {
			capturedComments.Add(1)
			out.Write([]byte(`{"comments":[],"total":0}`))
			return
		}
		a, e := o.Product.issues.GetAccount(r.Context(), accountID)
		if e == nil {
			_, e = o.Product.issues.UpdateAccount(r.Context(), a.ID, a.Label, a.Email, a.TokenRef, replacement.URL, a.TokenExpiresAt)
		}
		if e != nil {
			t.Error(e)
			out.WriteHeader(500)
			return
		}
		out.Write([]byte(issueJSON("captured account remains selected for the whole poll")))
	}))
	defer captured.Close()
	story := seedWatcherStory(t, w, captured.URL)
	accountID = story.AccountID
	if e := w.pollStory(context.Background(), story); e != nil {
		t.Fatal(e)
	}
	if capturedComments.Load() != 1 || replacementCalls.Load() != 0 {
		t.Fatal("poll switched to newly persisted account", capturedComments.Load(), replacementCalls.Load())
	}
	after, e := o.Product.issues.GetAccount(context.Background(), accountID)
	if e != nil || after.BaseURL != replacement.URL {
		t.Fatal("actual account mutation did not occur", after, e)
	}
}
