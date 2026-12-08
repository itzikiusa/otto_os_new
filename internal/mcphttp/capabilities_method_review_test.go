package mcphttp

import (
	"strings"
	"testing"
)

func TestMCPCapabilityUnsupportedMethodSourceGuards(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tail := range []string{"code-search", "context-packet", "proof-pack"} {
		for _, tc := range []struct {
			user string
			code int
		}{{"", 401}, {"viewer", 403}, {"root", 405}, {"outsider", 405}} {
			w := f.request(t, tc.user, "PURGE", "/api/v1/workspaces/ws/mcp/"+tail, "{")
			if w.Code != tc.code {
				t.Fatalf("%s %s status%d want%d: %s", tail, tc.user, w.Code, tc.code, w.Body)
			}
			if tc.code == 405 && !strings.Contains(w.Header().Get("Allow"), map[string]string{"code-search": "GET", "context-packet": "POST", "proof-pack": "GET"}[tail]) {
				t.Fatal(w.Header())
			}
		}
	}
}
