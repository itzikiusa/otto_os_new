package mcphttp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPCapabilityQueryUnsignedLeadingPlus(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "a"), []byte("Alpha\nAlpha\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='ws'", root); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{"%2B1", "%2B0001"} {
		w := f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/code-search?q=Alpha&max="+q, "")
		if w.Code != 200 {
			t.Fatalf("Rust usize accepts leading plus: %d %s", w.Code, w.Body)
		}
		var body struct {
			Matches   []any
			Truncated bool
		}
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil {
			t.Fatal(e)
		}
		if len(body.Matches) != 1 || !body.Truncated {
			t.Fatal(w.Body)
		}
	}
	for _, q := range []string{"%2B", "%2B%2B1", "%2B-1", "%2B18446744073709551616"} {
		w := f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/code-search?q=Alpha&max="+q, "")
		want := "invalid digit found in string"
		if strings.Contains(q, "184467") {
			want = "number too large to fit in target type"
		}
		if w.Code != 400 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
	}
}
