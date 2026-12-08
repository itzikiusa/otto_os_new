package browser

import (
	"context"
	"io"
	"net/http"
	"os"
	"otto/internal/sqlast"
	"sync/atomic"
	"testing"
	"time"
)

// Coordinator-only actual dependency execution. The normal private leaf gate
// does not start or build any support helper; the frozen Go-parser path must
// later satisfy this same interface and the source oracle matrix directly.
func TestActualPlainReaderHTTPParserQueryComposition(t *testing.T) {
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		t.Skip("requires explicit coordinator-built dependency executable")
	}
	parser, err := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 10 * time.Second, IdleTimeout: time.Second, QueueCapacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer parser.Close()
	var hits atomic.Int32
	r, _ := readerFixture(t, parser, nil, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<title> Real  page </title><main><h1>Hello</h1><p id="a">Body</p></main>`)
	})
	if _, err := r.QueryShared(context.Background(), "w", "http://fixture.test/", "[", false); err == nil || err.Error() != `navigation failed: bad selector "[": EndOfLine` {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("syntax failure performed navigation")
	}
	matches, err := r.QueryShared(context.Background(), "w", "http://fixture.test/#one", "main > p", false)
	if err != nil || len(matches) != 1 || matches[0].OuterHTML != `<p id="a">Body</p>` || matches[0].Text != "Body" {
		t.Fatal(matches, err)
	}
	page, err := r.PageShared(context.Background(), "w", "http://fixture.test/#two", false)
	// Source readability skips its six noise tags, not head/title; the later
	// markdown walk skips script/style only, retaining the title's inner spaces.
	if err != nil || page.Title != "Real page" || page.Markdown != "Real  page\n# Hello\nBody" || !page.Degraded || page.Engine != "fallback" || hits.Load() != 1 {
		t.Fatal(page, hits.Load(), err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	v, err := parser.ExtractHTML(context.Background(), "<p>borrowed</p>")
	if err != nil || v.Markdown != "borrowed" {
		t.Fatal("reader closed borrowed parser", v, err)
	}
}
