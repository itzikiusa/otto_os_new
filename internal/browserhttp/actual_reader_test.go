package browserhttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/browser"
	"otto/internal/sqlast"
	"testing"
	"time"
)

// Root-only explicit existing prebuilt dependency execution. No helper build,
// source daemon, Lightpanda, installed browser or external request is invoked.
func TestActualBrowserHTTPReaderRoutes(t *testing.T) {
	binary := os.Getenv("OTTO_SQL_AST_TEST_BINARY")
	if binary == "" {
		t.Skip("requires root supplied existing prebuilt HTML parser")
	}
	parser, e := sqlast.NewClient(sqlast.ClientOptions{Executable: binary, RequestTimeout: 10 * time.Second, IdleTimeout: time.Second, QueueCapacity: 2})
	if e != nil {
		t.Fatal(e)
	}
	defer parser.Close()
	f := setupWithParser(t, parser)
	w := call(f.h, "GET", "/api/v1/workspaces/w/browser/query?url=http://fixture.test/&selector=%5B", "")
	if w.Code != 400 || f.hits.Load() != 0 {
		t.Fatal(w.Code, w.Body.String(), f.hits.Load())
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/page?url=http://fixture.test/", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var page browser.Page
	if e = json.Unmarshal(w.Body.Bytes(), &page); e != nil || page.Title != "" || page.HTML != "<p>x</p>" || page.Markdown != "x" || page.Engine != "fallback" || !page.Degraded {
		t.Fatal(page, e)
	}
	w = call(f.h, "GET", "/api/v1/workspaces/w/browser/query?url=http://fixture.test/&selector=p", "")
	if w.Code != 200 || w.Body.String() != `{"matches":[{"selector":"p","outer_html":"<p>x</p>","text":"x"}]}` || f.hits.Load() != 1 {
		t.Fatal(w.Code, w.Body.String(), f.hits.Load())
	}
	// Handler/reader composition borrows parser. It remains callable directly.
	if _, e = parser.ExtractHTML(context.Background(), "<p>borrowed</p>"); e != nil {
		t.Fatal(e)
	}
}
