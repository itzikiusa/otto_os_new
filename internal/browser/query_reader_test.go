package browser

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/netguard"
	"otto/internal/sqlast"
	"sync/atomic"
	"testing"
	"time"
)

type queryParser struct{ extracts, selects, closed atomic.Int32 }

func (p *queryParser) ExtractHTML(ctx context.Context, s string) (sqlast.HTMLExtract, error) {
	p.extracts.Add(1)
	if err := ctx.Err(); err != nil {
		return sqlast.HTMLExtract{}, err
	}
	return sqlast.HTMLExtract{Title: "T", Markdown: "x"}, nil
}
func (p *queryParser) SelectHTML(ctx context.Context, s, selector string) ([]sqlast.HTMLMatch, error) {
	p.selects.Add(1)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if selector == "[" {
		return nil, &sqlast.HTMLSelectorError{Message: `bad selector "[": EndOfLine`}
	}
	if s == "" {
		return []sqlast.HTMLMatch{}, nil
	}
	return []sqlast.HTMLMatch{{Selector: selector, OuterHTML: "<p>x</p>", Text: "x"}}, nil
}
func (p *queryParser) CheckHTMLSelector(context.Context, string) error      { return nil }
func (p *queryParser) MarkdownHTML(context.Context, string) (string, error) { return "x", nil }
func (p *queryParser) Close() error                                         { p.closed.Add(1); return nil }
func readerFixture(t *testing.T, p sqlast.HTMLParser, cache *PageCache, h http.HandlerFunc) (*PlainReader, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	g := &netguard.Guard{Resolver: fixtureResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, n, srv.Listener.Addr().String())
	}}
	r, e := NewPlainReader(PlainReaderOptions{Parser: p, Guard: g, Cache: cache})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { r.Close() })
	return r, srv
}
func TestQueryRejectsBeforeNavigationAndReusesSettledPage(t *testing.T) {
	parser := new(queryParser)
	var hits atomic.Int32
	r, _ := readerFixture(t, parser, nil, func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); io.WriteString(w, "<p>x</p>") })
	ctx := context.Background()
	if _, err := r.QueryShared(ctx, "w", "http://fixture.test/", "[", false); err == nil || err.Error() != `navigation failed: bad selector "[": EndOfLine` {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("invalid selector navigated")
	}
	a, err := r.QueryShared(ctx, "w", "http://fixture.test/#x", "p", false)
	if err != nil || len(a) != 1 || a[0].Text != "x" {
		t.Fatal(a, err)
	}
	b, err := r.QueryShared(ctx, "w", "http://fixture.test/#y", "body p", false)
	if err != nil || len(b) != 1 {
		t.Fatal(b, err)
	}
	if hits.Load() != 1 || parser.extracts.Load() != 1 {
		t.Fatal("same settled page not reused", hits.Load(), parser.extracts.Load())
	}
	page, err := r.PageShared(ctx, "w", "http://fixture.test/", false)
	if err != nil || page.Engine != "fallback" || !page.Degraded || page.HTML != "<p>x</p>" {
		t.Fatal(page, err)
	}
	if _, err = r.Query(ctx, "http://fixture.test/", "p"); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 2 {
		t.Fatal("uncached query did not navigate")
	}
}
func TestPlainReaderCloseCancelsJoinsAndBorrowsCacheParser(t *testing.T) {
	parser := new(queryParser)
	cache := NewPageCache()
	entered, done := make(chan struct{}), make(chan struct{})
	r, _ := readerFixture(t, parser, cache, func(w http.ResponseWriter, req *http.Request) {
		close(entered)
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "x")
		w.(http.Flusher).Flush()
		<-req.Context().Done()
		close(done)
	})
	result := make(chan error, 1)
	go func() { _, e := r.Page(context.Background(), "http://fixture.test/"); result <- e }()
	<-entered
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-result:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("owned request did not join")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("upstream request remained alive")
	}
	if parser.closed.Load() != 0 {
		t.Fatal("borrowed parser closed")
	}
	if _, e := r.Page(context.Background(), "http://fixture.test/"); !errors.Is(e, ErrReaderClosed) {
		t.Fatal(e)
	}
	cache.put(cacheKey("w", "https://cached.test/"), Page{URL: "https://cached.test/", Title: "borrowed"})
	other, e := NewPlainReader(PlainReaderOptions{Parser: parser, Cache: cache})
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	p, e := other.PageShared(context.Background(), "w", "https://cached.test/", false)
	if e != nil || p.Title != "borrowed" {
		t.Fatal("cache not borrowed", p, e)
	}
}
func TestPlainReaderRequiresParserDefaultGuardAndQueryDependencies(t *testing.T) {
	if _, err := NewPlainReader(PlainReaderOptions{}); err == nil {
		t.Fatal("nil parser")
	}
	if _, err := NewQueryService(nil, nil); err == nil {
		t.Fatal("nil query deps")
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1) }))
	defer srv.Close()
	r, e := NewPlainReader(PlainReaderOptions{Parser: new(queryParser)})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if _, e = r.Page(context.Background(), srv.URL); e == nil || hits.Load() != 0 {
		t.Fatal("default guard bypassed", e)
	}
}
