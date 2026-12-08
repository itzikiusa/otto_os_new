package mcphttp

import (
	"testing"
)

func TestMCPCapabilityScratchPrecedesFeatureAndExtraction(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, ws := range []string{"scratch", "%73cratch"} {
		for _, tc := range []struct{ user, method, tail, body string }{{"root", "GET", "code-search", ""}, {"root", "POST", "context-packet", "{"}, {"root", "GET", "proof-pack?repo_id=missing", ""}, {"viewer", "PURGE", "proof-pack", "{"}} {
			path := "/api/v1/workspaces/" + ws + "/mcp/" + tc.tail
			unauthorized := f.request(t, "", tc.method, path, tc.body)
			if unauthorized.Code != 401 {
				t.Fatalf("authentication before scratch: %d %s", unauthorized.Code, unauthorized.Body)
			}
			w := f.request(t, tc.user, tc.method, path, tc.body)
			if w.Code != 404 || w.Body.Len() != 0 {
				t.Fatalf("source scratch before feature/extraction: %s %s %d %s", tc.method, path, w.Code, w.Body)
			}
		}
	}
}
