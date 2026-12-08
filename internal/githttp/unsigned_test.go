package githttp

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitUnsignedExtractionAndLargeHunkIndexesReachBusinessGuards(t *testing.T) {
	f := fixtureHTTP(t)
	repo := register(t, f)
	path := "file"
	os.WriteFile(filepath.Join(f.root, path), []byte("old\n"), 0600)
	fixtureGit(t, f.root, "add", path)
	fixtureGit(t, f.root, "commit", "-m", "seed")
	os.WriteFile(filepath.Join(f.root, path), []byte("new\n"), 0600)
	parsed, err := f.handler.local(repo, false).Diff(context.Background(), gitservice.DiffTarget{Kind: "worktree"}, gitservice.DiffOptions{Path: &path})
	if err != nil || len(parsed.Files) != 1 || len(parsed.Files[0].Hunks) != 1 {
		t.Fatal(parsed, err)
	}
	base := map[string]any{"path": path, "hunk_header": parsed.Files[0].Hunks[0].Header, "fingerprint": parsed.Files[0].Fingerprint, "op": "stage"}
	for _, test := range []struct {
		index   any
		lines   any
		status  int
		message string
	}{{1.5, nil, 422, "expected usize"}, {uint64(^uint64(0)), nil, 409, "refresh and retry"}, {0, []uint64{^uint64(0)}, 400, "lines out of range"}} {
		base["hunk_index"] = test.index
		base["lines"] = test.lines
		body, _ := json.Marshal(base)
		got := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/stage-hunk", string(body), "")
		if got.Code != test.status || !strings.Contains(got.Body.String(), test.message) {
			t.Errorf("%s: %d %s", body, got.Code, got.Body.String())
		}
	}
	got := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs/7/comments", `{"body":"x","line":1.5}`, "")
	if got.Code != 422 || !strings.Contains(got.Body.String(), "expected u32") {
		t.Fatalf("u32 %d %s", got.Code, got.Body.String())
	}
}
