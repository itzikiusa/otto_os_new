package workgraphhttp

import (
	"otto/internal/workgraph"
	"testing"
)

// policy.rs1091 uses `get` (GET alone), while its credential write
// classification separately excludes HEAD/OPTIONS. Do not collapse the axes.
func TestSourceMissionControlHEADRequiresEditButGETUsesView(t *testing.T) {
	f := fixture(t)
	item := f.item(t, workgraph.KindReview, "private-review", "private review", f.ws)
	for _, path := range []string{"/summary", "/items", "/graph", "/items/" + item.ID} {
		expect(t, f.call(t, "GET", path, "", "viewer"), 200)
		denied := f.call(t, "HEAD", path, "", "viewer")
		expect(t, denied, 403)
		if denied.Body.Len() != 0 || denied.Header().Get("Content-Length") == "" {
			t.Fatal("source denied HEAD framing", denied.Header(), denied.Body.String())
		}
		allowed := f.call(t, "HEAD", path, "", "user")
		expect(t, allowed, 200)
		if allowed.Body.Len() != 0 || allowed.Header().Get("Content-Length") == "" {
			t.Fatal("source allowed HEAD framing", allowed.Header(), allowed.Body.String())
		}
	}
}
