package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/netguard"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fixtureEngine struct {
	fetch  func(context.Context, string) (Page, error)
	login  func(context.Context, string, string, string) (bool, error)
	usable bool
	calls  atomic.Int32
}

func (e *fixtureEngine) FetchPage(c context.Context, u string) (Page, error) {
	e.calls.Add(1)
	return e.fetch(c, u)
}
func (e *fixtureEngine) Login(c context.Context, u, a, b string) (bool, error) {
	if e.login != nil {
		return e.login(c, u, a, b)
	}
	return false, UnsupportedLogin()
}
func (e *fixtureEngine) Name() string      { return "fixture" }
func (e *fixtureEngine) Usable() bool      { return e.usable }
func (e *fixtureEngine) OwnsProcess() bool { return false }
func pageEngine() *fixtureEngine {
	return &fixtureEngine{usable: true, fetch: func(_ context.Context, u string) (Page, error) {
		return Page{URL: u, HTML: "<p>ok</p>", Markdown: "ok", Engine: "fixture"}, nil
	}}
}
func TestSourceEngineErrorAndPageWire(t *testing.T) {
	for _, tc := range []struct {
		e    *EngineError
		want string
	}{{&EngineError{Kind: Unavailable, Message: "down"}, "engine unavailable: down"}, {&EngineError{Kind: Navigation, Message: "bad"}, "navigation failed: bad"}, {&EngineError{Kind: TooLarge, Limit: PageByteCap}, "page too large (cap 2097152 bytes)"}, {&EngineError{Kind: Timeout, Seconds: 30}, "timed out after 30s"}} {
		if tc.e.Error() != tc.want {
			t.Fatal(tc.e.Error())
		}
	}
	b, _ := json.Marshal(Page{})
	if string(b) != `{"url":"","title":"","html":"","markdown":"","degraded":false,"engine":""}` {
		t.Fatal(string(b))
	}
	if UnsupportedLogin().Error() != "engine unavailable: this engine does not support login()" {
		t.Fatal(UnsupportedLogin())
	}
}
func TestSourceUnavailableRetryDenylistAndExpiry(t *testing.T) {
	p := pageEngine()
	p.fetch = func(context.Context, string) (Page, error) {
		return Page{}, &EngineError{Kind: Unavailable, Message: "socket"}
	}
	f := pageEngine()
	s, _ := NewService(p, f, nil)
	s.retryDelay = 0
	now := time.Now()
	s.now = func() time.Time { return now }
	for i := 0; i < 4; i++ {
		if _, err := s.Page(context.Background(), "https://example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if p.calls.Load() != 6 || f.calls.Load() != 4 {
		t.Fatal(p.calls.Load(), f.calls.Load())
	}
	now = now.Add(10 * time.Minute)
	s.Page(context.Background(), "https://example.com")
	s.Page(context.Background(), "https://example.com")
	if p.calls.Load() != 8 {
		t.Fatal("expired failed probe did not rearm", p.calls.Load())
	}
	now = now.Add(10 * time.Minute)
	p.fetch = func(_ context.Context, u string) (Page, error) { return Page{URL: u}, nil }
	s.Page(context.Background(), "https://example.com")
	s.Page(context.Background(), "https://example.com")
	if p.calls.Load() != 10 || len(s.denylist) != 0 {
		t.Fatal("success did not clear denylist")
	}
}
func TestSourceTerminalErrorsDoNotFallback(t *testing.T) {
	for _, kind := range []ErrorKind{Navigation, TooLarge, Timeout} {
		p, f := pageEngine(), pageEngine()
		p.fetch = func(context.Context, string) (Page, error) { return Page{}, &EngineError{Kind: kind} }
		s, _ := NewService(p, f, nil)
		_, err := s.Page(context.Background(), "https://x.test")
		if err == nil || p.calls.Load() != 1 || f.calls.Load() != 0 {
			t.Fatal(kind, err)
		}
	}
	p, f := pageEngine(), pageEngine()
	p.usable = false
	s, _ := NewService(p, f, nil)
	s.Page(context.Background(), "https://x.test")
	if p.calls.Load() != 0 || f.calls.Load() != 1 {
		t.Fatal("unusable engine was attempted")
	}
}
func TestSourceCacheScopeFragmentFreshCompletionAndClone(t *testing.T) {
	p := pageEngine()
	s, _ := NewService(p, pageEngine(), nil)
	c := context.Background()
	a, _ := s.PageShared(c, "a", "https://example.com/x#one", false)
	a.Title = "mutated"
	b, _ := s.PageShared(c, "a", "https://example.com/x#two", false)
	if p.calls.Load() != 1 || b.Title != "" {
		t.Fatal("fragment cache/immutable snapshot", p.calls.Load(), b)
	}
	s.PageShared(c, "b", "https://example.com/x", false)
	s.PageShared(c, "a", "https://example.com/x", true)
	if p.calls.Load() != 3 {
		t.Fatal("scope/fresh isolation", p.calls.Load())
	}
	// Source assigns cache.at in put, after completion, despite start-time comment.
	started, finish := make(chan struct{}), make(chan struct{})
	p.fetch = func(ctx context.Context, u string) (Page, error) {
		close(started)
		select {
		case <-finish:
			return Page{URL: u}, nil
		case <-ctx.Done():
			return Page{}, ctx.Err()
		}
	}
	done := make(chan error, 2)
	go func() { _, e := s.PageShared(c, "a", "https://example.com/new", false); done <- e }()
	<-started
	go func() { _, e := s.PageShared(c, "a", "https://example.com/new", true); done <- e }()
	time.Sleep(15 * time.Millisecond)
	close(finish)
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if p.calls.Load() != 4 {
		t.Fatal("fresh waiter did not share completed render", p.calls.Load())
	}
}
func TestSourceSingleflightCancellationErrorsAndLoginInvalidation(t *testing.T) {
	p := pageEngine()
	s, _ := NewService(p, pageEngine(), nil)
	started := make(chan struct{})
	p.fetch = func(ctx context.Context, u string) (Page, error) {
		close(started)
		<-ctx.Done()
		return Page{}, ctx.Err()
	}
	c, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { _, e := s.PageShared(c, "w", "https://a.test", false); done <- e }()
	<-started
	waiter, stop := context.WithCancel(context.Background())
	stop()
	if _, err := s.PageShared(waiter, "w", "https://a.test", false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cancel()
	<-done
	if len(s.cache.gates) != 0 {
		t.Fatal("cancelled gate retained")
	}
	p.fetch = func(_ context.Context, u string) (Page, error) {
		return Page{URL: "https://final.test/", HTML: "body"}, nil
	}
	s.PageShared(context.Background(), "w", "https://a.test", false)
	s.PageShared(context.Background(), "z", "https://final.test/", false)
	p.login = func(context.Context, string, string, string) (bool, error) {
		return false, &EngineError{Kind: Navigation, Message: "login failed"}
	}
	s.Login(context.Background(), "https://final.test/", "private-user", "private-pass")
	if len(s.cache.entries) != 0 {
		t.Fatal("failed login did not invalidate final/requested host across scopes")
	}
}
func TestSourceCacheBudgetsExpiryAndDenylistCap(t *testing.T) {
	cache := NewPageCache()
	now := time.Now()
	cache.now = func() time.Time { return now }
	for i := 0; i < 33; i++ {
		cache.put(fmt.Sprint(i), Page{HTML: "a"})
		now = now.Add(time.Millisecond)
	}
	if len(cache.entries) != 32 {
		t.Fatal(len(cache.entries))
	}
	if _, ok := cache.entries["0"]; ok {
		t.Fatal("oldest not evicted")
	}
	now = now.Add(time.Minute)
	if _, ok := cache.get("1", time.Time{}); ok {
		t.Fatal("TTL ignored")
	}
	cache.put("huge", Page{HTML: strings.Repeat("x", PageCacheMaxBytes+1)})
	if _, ok := cache.entries["huge"]; ok {
		t.Fatal("oversized page cached")
	}
	cache.put("one", Page{HTML: strings.Repeat("x", PageCacheMaxBytes)})
	cache.put("two", Page{Markdown: "a"})
	if len(cache.entries) != 1 || cache.bytes != 1 {
		t.Fatal("byte eviction", cache.bytes)
	}
	s, _ := NewService(pageEngine(), pageEngine(), nil)
	for i := 0; i < 1100; i++ {
		s.recordFailure(fmt.Sprint(i))
	}
	if len(s.denylist) != 1024 {
		t.Fatal("unbounded denylist")
	}
}

type fixtureResolver struct{}

func (fixtureResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func privateFetcher(t *testing.T, h http.HandlerFunc) (*Fetcher, func()) {
	t.Helper()
	server := httptest.NewServer(h)
	g := &netguard.Guard{Resolver: fixtureResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, server.Listener.Addr().String())
	}}
	return NewFetcher(g), server.Close
}
func TestSourceRawFetchCapLossyStatusContentTypes(t *testing.T) {
	for _, ct := range []string{"", "TEXT/HTML; charset=utf8", "text/plain", "application/json", "application/xhtml+xml", "x/demo+json", "x/demo+xml"} {
		t.Run(ct, func(t *testing.T) {
			f, close := privateFetcher(t, func(w http.ResponseWriter, r *http.Request) {
				if ct != "" {
					w.Header().Set("Content-Type", ct)
				}
				w.WriteHeader(503)
				w.Write([]byte{'x', 0xff, 'y'})
			})
			defer close()
			s, e := f.FetchRaw(context.Background(), "http://fixture.test/")
			if e != nil || s != "x�y" {
				t.Fatal(s, e)
			}
		})
	}
	f, close := privateFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		io.WriteString(w, "pdf")
	})
	defer close()
	_, err := f.FetchRaw(context.Background(), "http://fixture.test/")
	var ee *EngineError
	if !errors.As(err, &ee) || ee.Kind != Navigation || !strings.Contains(ee.Message, "not a web page (application/pdf)") {
		t.Fatal(err)
	}
	big, stop := privateFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		io.Copy(w, strings.NewReader(strings.Repeat("x", PageByteCap+1)))
	})
	defer stop()
	_, err = big.FetchRaw(context.Background(), "http://fixture.test/")
	if !errors.As(err, &ee) || ee.Kind != TooLarge || ee.Limit != PageByteCap {
		t.Fatal(err)
	}
}
func TestSourceRawAbsoluteBudgetAndDefaultLocalGuard(t *testing.T) {
	var calls atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); io.WriteString(w, "secret") }))
	defer private.Close()
	if _, err := NewFetcher(&netguard.Guard{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}).FetchRaw(context.Background(), private.URL); err == nil || calls.Load() != 0 {
		t.Fatal("private address reached", err)
	}
	f, close := privateFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		for i := 0; i < 30; i++ {
			io.WriteString(w, "x")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
	defer close()
	f.budget = 45 * time.Millisecond
	start := time.Now()
	_, err := f.FetchRaw(context.Background(), "http://fixture.test/")
	var ee *EngineError
	if !errors.As(err, &ee) || ee.Kind != Timeout || ee.Seconds != 1 || time.Since(start) > 300*time.Millisecond {
		t.Fatal("absolute budget", err, time.Since(start))
	}
}
func TestSourceSharedConcurrentReaders(t *testing.T) {
	p := pageEngine()
	var wg sync.WaitGroup
	s, _ := NewService(p, pageEngine(), nil)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := s.PageShared(context.Background(), "w", "https://x.test", false); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if p.calls.Load() != 1 {
		t.Fatal(p.calls.Load())
	}
}

func TestSourceRustLossyGroupingAndInvalidContentTypeHeader(t *testing.T) {
	for _, tc := range []struct {
		raw  []byte
		want string
	}{{[]byte{0xff, 0xff}, "��"}, {[]byte{0xe2, 0x82}, "�"}, {[]byte{'a', 0xf0, 0x9f, 'b'}, "a�b"}} {
		f, close := privateFetcher(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Write(tc.raw)
		})
		got, err := f.FetchRaw(context.Background(), "http://fixture.test/")
		close()
		if err != nil || got != tc.want {
			t.Fatalf("%x => %q want %q (%v)", tc.raw, got, tc.want, err)
		}
	}
	f, close := privateFetcher(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/π")
		io.WriteString(w, "text")
	})
	defer close()
	if got, err := f.FetchRaw(context.Background(), "http://fixture.test/"); err != nil || got != "text" {
		t.Fatal("source HeaderValue.to_str failure ignores content type", got, err)
	}
	if IsPageContentType("APPLİCATION/JSON") {
		t.Fatal("source only ASCII lowercases MIME")
	}
}
func TestSourceCanonicalCacheHostAndRequiredDependencies(t *testing.T) {
	if cacheKey("w", "HTTPS://EXAMPLE.COM:443/a#x") != "w\nhttps://example.com/a" {
		t.Fatal(cacheKey("w", "HTTPS://EXAMPLE.COM:443/a#x"))
	}
	if hostOf("https://BÜCHER.example/") != "xn--bcher-kva.example" {
		t.Fatal(hostOf("https://BÜCHER.example/"))
	}
	if _, err := NewService(nil, pageEngine(), nil); err == nil {
		t.Fatal("missing primary accepted")
	}
	if _, err := NewFallback(nil, nil); err == nil {
		t.Fatal("missing extractor accepted")
	}
	s, _ := NewService(pageEngine(), pageEngine(), nil)
	if s.EngineName() != "fixture" || s.HasSidecar() {
		t.Fatal("identity/ownership")
	}
}
