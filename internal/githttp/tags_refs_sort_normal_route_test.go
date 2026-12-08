package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

// TestTagsAndRefsSortParityNormalRoute verifies local/remote branches sort
// lexicographically and tags sort newest-creatordate-first with deterministic
// name-ascending tie-break (matching native Rust plumbing.rs:1048-1054).
func TestTagsAndRefsSortParityNormalRoute(t *testing.T) {
	f := fixtureHTTP(t)
	t.Setenv("GIT_COMMITTER_DATE", "2025-01-01T00:00:00Z")
	fixtureGit(t, f.root, "commit", "--allow-empty", "--date=2025-01-01T00:00:00Z", "-m", "Initial tag fixture")
	fixtureGit(t, f.root, "branch", "zeta-branch")
	fixtureGit(t, f.root, "branch", "alpha-branch")
	fixtureGit(t, f.root, "tag", "v1.0.0-b")
	fixtureGit(t, f.root, "tag", "v1.0.0-a")
	if err := os.WriteFile(filepath.Join(f.root, "newer.txt"), []byte("newer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "newer.txt")
	t.Setenv("GIT_COMMITTER_DATE", "2030-01-01T00:00:00Z")
	fixtureGit(t, f.root, "commit", "--date=2030-01-01T00:00:00Z", "-m", "Newer commit")
	fixtureGit(t, f.root, "tag", "v2.0.0")
	repo := register(t, f)

	resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/refs", "", "")
	if resp.Code != 200 {
		t.Fatalf("refs: %d %s", resp.Code, resp.Body.String())
	}
	var refs gitservice.RefsResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &refs); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(refs.Local); i++ {
		if refs.Local[i-1].Name > refs.Local[i].Name {
			t.Fatalf("local branches not lexicographically sorted: %+v", refs.Local)
		}
	}
	if len(refs.Tags) != 3 || refs.Tags[0].Name != "v2.0.0" || refs.Tags[1].Name != "v1.0.0-a" || refs.Tags[2].Name != "v1.0.0-b" {
		t.Fatalf("unexpected tag sort order (want v2.0.0, v1.0.0-a, v1.0.0-b): %+v", refs.Tags)
	}
}
