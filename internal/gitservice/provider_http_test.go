package gitservice

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func providerRequest(t *testing.T, method, url, auth string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", auth)
	return req
}
func TestProviderHTTPRetriesReadsButNeverAmbiguousWriteAndClassifiesQuota(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch r.URL.Path {
		case "/retry":
			if n%2 == 1 {
				w.WriteHeader(502)
				return
			}
			io.WriteString(w, "ok")
		case "/write":
			w.WriteHeader(502)
		case "/quota":
			w.Header().Set("Retry-After", "31")
			w.WriteHeader(403)
		case "/denied":
			w.WriteHeader(403)
			io.WriteString(w, `{"message":"denied"}`)
		}
	}))
	defer server.Close()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: NewProviderPageCache(), Sleep: func(context.Context, time.Duration) error { return nil }})
	text, err := client.Text(providerRequest(t, "GET", server.URL+"/retry", "token"))
	if err != nil || text != "ok" || calls.Load() != 2 {
		t.Fatalf("read=%s err=%v calls=%d", text, err, calls.Load())
	}
	_, err = client.Text(providerRequest(t, "POST", server.URL+"/write", "token"))
	errorKind(t, err, core.Upstream)
	if calls.Load() != 3 {
		t.Fatal("ambiguous write retried")
	}
	_, err = client.Text(providerRequest(t, "GET", server.URL+"/quota", "token"))
	errorKind(t, err, core.Upstream)
	if !strings.Contains(err.Error(), "retry in 31s") {
		t.Fatal(err)
	}
	_, err = client.Text(providerRequest(t, "GET", server.URL+"/denied", "token"))
	errorKind(t, err, core.Forbidden)
}
func TestProviderCacheSeparatesCredentialsETagAndFailedWriteInvalidates(t *testing.T) {
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(502)
			return
		}
		gets.Add(1)
		w.Header().Set("ETag", `"tag"`)
		if r.Header.Get("If-None-Match") == `"tag"` {
			w.WriteHeader(304)
			return
		}
		io.WriteString(w, r.Header.Get("Authorization"))
	}))
	defer server.Close()
	memo := NewProviderPageCache()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: memo})
	url := server.URL + "/repos/o/r/pulls/1"
	for _, auth := range []string{"A", "A", "B"} {
		body, _, err := client.GetCachedPage(providerRequest(t, "GET", url, auth))
		if err != nil || body != auth {
			t.Fatalf("body=%s err=%v", body, err)
		}
	}
	if gets.Load() != 2 {
		t.Fatal(gets.Load())
	}
	memo.mu.Lock()
	for key, slot := range memo.entries {
		slot.fetched = slot.fetched.Add(-16 * time.Second)
		memo.entries[key] = slot
	}
	memo.mu.Unlock()
	body, _, err := client.GetCachedPage(providerRequest(t, "GET", url, "A"))
	if err != nil || body != "A" || gets.Load() != 3 {
		t.Fatalf("etag=%s err=%v calls=%d", body, err, gets.Load())
	}
	_, err = client.Text(providerRequest(t, "POST", server.URL+"/repos/o/r/issues/1/comments", "A"))
	errorKind(t, err, core.Upstream)
	_, _, err = client.GetCachedPage(providerRequest(t, "GET", url, "A"))
	if err != nil || gets.Load() != 4 {
		t.Fatalf("failed-write invalidation err=%v calls=%d", err, gets.Load())
	}
}
func TestProviderCacheWriteGenerationPreventsOldReadRepopulating(t *testing.T) {
	first := make(chan struct{})
	release := make(chan struct{})
	var gets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			io.WriteString(w, "{}")
			return
		}
		if gets.Add(1) == 1 {
			close(first)
			<-release
			io.WriteString(w, "old")
		} else {
			io.WriteString(w, "new")
		}
	}))
	defer server.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: NewProviderPageCache()})
	url := server.URL + "/repos/o/r/pulls/1"
	old := make(chan string, 1)
	go func() { body, _, _ := client.GetCachedPage(providerRequest(t, "GET", url, "A")); old <- body }()
	<-first
	if _, err := client.Text(providerRequest(t, "POST", url+"/comments", "A")); err != nil {
		t.Fatal(err)
	}
	body, _, err := client.GetCachedPage(providerRequest(t, "GET", url, "A"))
	if err != nil || body != "new" {
		t.Fatalf("new=%s err=%v", body, err)
	}
	close(release)
	if body := <-old; body != "old" {
		t.Fatal(body)
	}
	body, _, err = client.GetCachedPage(providerRequest(t, "GET", url, "A"))
	if err != nil || body != "new" || gets.Load() != 2 {
		t.Fatalf("stale refill=%s err=%v calls=%d", body, err, gets.Load())
	}
}
func TestProviderCustomAuthRedirectNeverLeavesInitialOrigin(t *testing.T) {
	var escaped atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { escaped.Add(1) }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer server.Close()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{SameOriginRedirects: true})
	req := providerRequest(t, "GET", server.URL, "A")
	req.Header.Set("PRIVATE-TOKEN", "secret")
	_, err := client.Text(req)
	errorKind(t, err, core.Upstream)
	if escaped.Load() != 0 {
		t.Fatal("custom credential left origin")
	}
}

func TestProviderErrorNullAndJSONRecursionFollowSourceValueRules(t *testing.T) {
	if got := providerMessage(`{"message":null}`); got != "null" {
		t.Fatalf("null=%q", got)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat("[", 130)+"0"+strings.Repeat("]", 130))
	}))
	defer server.Close()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: NewProviderPageCache()})
	_, err := client.JSON(providerRequest(t, "GET", server.URL, "A"))
	errorKind(t, err, core.Upstream)
}

func TestProviderDirectJSONRejectsInvalidUTF8WhileCachedTextUsesLossy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'})
	}))
	defer server.Close()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: NewProviderPageCache()})
	_, err := client.JSON(providerRequest(t, "GET", server.URL, "A"))
	errorKind(t, err, core.Upstream)
	body, err := client.GetCachedJSON(providerRequest(t, "GET", server.URL, "A"))
	if err != nil || !strings.Contains(string(body), "�") {
		t.Fatalf("cached=%s err=%v", body, err)
	}
}

func TestProviderPaginationStopsAtOriginAndTwentyPages(t *testing.T) {
	var escaped atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { escaped.Add(1) }))
	defer other.Close()
	var origin string
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		next := origin + r.URL.Path + "?page=" + fmt.Sprint(pages.Load()+1)
		if r.URL.Path == "/escape" {
			next = other.URL
		}
		w.Header().Set("Link", "<"+next+`>; rel="next"`)
		io.WriteString(w, "[{}]")
	}))
	defer server.Close()
	origin = server.URL
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: NewProviderPageCache()})
	rows, err := client.PaginateJSON(providerRequest(t, "GET", origin+"/escape", "A"), "Authorization", "A", false)
	if err != nil || len(rows) != 1 || escaped.Load() != 0 {
		t.Fatalf("escaped=%d rows=%d err=%v", escaped.Load(), len(rows), err)
	}
	pages.Store(0)
	rows, err = client.PaginateJSON(providerRequest(t, "GET", origin+"/many", "A"), "Authorization", "A", true)
	if err != nil || len(rows) != 20 || pages.Load() != 20 {
		t.Fatalf("pages=%d rows=%d err=%v", pages.Load(), len(rows), err)
	}
}
func TestProviderCacheAllWaitersCancelAndRetryIsFresh(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			close(stopped)
			return
		}
		io.WriteString(w, "retry")
	}))
	defer server.Close()
	memo := NewProviderPageCache()
	client := NewProviderHTTP("Fixture", ProviderHTTPOptions{Cache: memo})
	ctx, cancel := context.WithCancel(context.Background())
	req := providerRequest(t, "GET", server.URL, "A").WithContext(ctx)
	done := make(chan error, 1)
	go func() { _, _, err := client.GetCachedPage(req); done <- err }()
	<-started
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancel swallowed")
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("abandoned request remained active")
	}
	body, _, err := client.GetCachedPage(providerRequest(t, "GET", server.URL, "A"))
	if err != nil || body != "retry" || calls.Load() != 2 {
		t.Fatalf("retry=%s err=%v calls=%d", body, err, calls.Load())
	}
}
func TestProviderCacheBudgetsAndGenerationPruneNeverGoBackwards(t *testing.T) {
	memo := NewProviderPageCache()
	memo.maxBytes = 8
	memo.maxBody = 4
	memo.maxEntries = 2
	memo.mu.Lock()
	now := time.Now()
	memo.storeLocked("a", providerPage{body: "1234", url: "https://example.invalid/repos/o/r/a", fetched: now}, 0)
	memo.storeLocked("b", providerPage{body: "5678", url: "https://example.invalid/repos/o/r/b", fetched: now.Add(time.Second)}, 0)
	memo.storeLocked("large", providerPage{body: "12345", url: "https://example.invalid/repos/o/r/a", fetched: now}, 0)
	memo.storeLocked("c", providerPage{body: "abcd", url: "https://example.invalid/repos/o/r/c", fetched: now.Add(2 * time.Second)}, 0)
	if memo.bytes != 8 || len(memo.entries) != 2 || memo.entries["a"].body != "" {
		t.Fatalf("bytes=%d entries=%v", memo.bytes, memo.entries)
	}
	memo.mu.Unlock()
	old := uint64(0)
	for i := 0; i < 1100; i++ {
		raw := fmt.Sprintf("https://example.invalid/repos/o/r%d/a", i)
		memo.Invalidate(raw)
		generation := memo.WriteGeneration(raw)
		if generation <= old {
			t.Fatal("generation went backwards")
		}
		old = generation
	}
	if memo.WriteGeneration("https://example.invalid/repos/o/r0/a") == 0 {
		t.Fatal("prune reset prior generation")
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	if len(memo.generations) > 1024 {
		t.Fatal("generation map unbounded")
	}
}
func TestProviderEmptyAuthorizationStillTakesPrecedenceOverPrivateToken(t *testing.T) {
	headers := http.Header{"Authorization": []string{""}, "Private-Token": []string{"secret"}}
	if providerPageKey("https://example.invalid/repos/a/b", headers) != providerPageKey("https://example.invalid/repos/a/b", http.Header{}) {
		t.Fatal("explicit empty Authorization must take source precedence")
	}
}
