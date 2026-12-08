package gitservice

import (
	"context"
	"testing"
)

func TestResolveRepoForCWDSourceLexicalSelection(t *testing.T) {
	s, _, ws := storeFixture(t)
	ctx := context.Background()
	// Direct persisted rows preserve source spellings;
	// CreateRepo deliberately normalizes and deduplicates its own inputs.
	for _, r := range []struct{ id, name, path string }{{"a", "a", "/repo"}, {"b", "b", "/repo/sub"}, {"d", "d", "/repo/../raw"}, {"e", "e", "/repo/"}} {
		if _, e := s.state.Writer.ExecContext(ctx, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES(?,?,?,?,?)`, r.id, ws, r.name, r.path, "2026-01-01T00:00:00Z"); e != nil {
			t.Fatal(e)
		}
	}
	for _, tc := range []struct{ cwd, want string }{{"/repo", "a"}, {"/repo/sub/file", "b"}, {"/repository", ""}, {"/repo/../raw/file", "d"}, {"/repo//file", "e"}, {"/repo/./sub", "a"}} {
		got, e := s.ResolveRepoForCWD(ctx, ws, tc.cwd)
		if e != nil {
			t.Fatal(e)
		}
		if tc.want == "" {
			if got != nil {
				t.Fatalf("%q=%v", tc.cwd, *got)
			}
		} else if got == nil || *got != tc.want {
			t.Fatalf("%q=%v want%s", tc.cwd, got, tc.want)
		}
	}
	if got, e := s.ResolveRepoForCWD(ctx, "foreign", "/repo/sub"); e != nil || got != nil {
		t.Fatalf("foreign=%v %v", got, e)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := s.ResolveRepoForCWD(canceled, ws, "/repo"); e == nil {
		t.Fatal("canceled read succeeded")
	}
	if e := s.state.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e := s.ResolveRepoForCWD(ctx, ws, "/repo"); e == nil {
		t.Fatal("closed read succeeded")
	}
}
