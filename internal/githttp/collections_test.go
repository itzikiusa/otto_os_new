package githttp

import (
	"os"
	"otto/internal/gitcmd"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectionHTTPCommitsOnlyCollectionsAndLeavesOtherStagedWork(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	fixtureGit(t, f.root, "commit", "--allow-empty", "-m", "base")
	bare := t.TempDir()
	fixtureGit(t, bare, "init", "--bare")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	if err := os.WriteFile(filepath.Join(f.root, "user-work"), []byte("private work"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "user-work")
	base := "/api/v1/repos/" + repo.ID + "/api-collections"
	got := request(t, f, "POST", base+"/push", `{"files":[{"name":"A","content":"{}"}],"message":"collections"}`, "")
	if got.Code != 200 {
		t.Fatalf("push=%d %s", got.Code, got.Body.String())
	}
	cmd := gitcmd.HardenedStdCommand("diff", "--cached", "--name-only")
	gitcmd.TestHermetic(cmd)
	cmd.Dir = f.root
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "user-work" {
		t.Fatalf("staged=%s err=%v", out, err)
	}
	pull := request(t, f, "POST", base+"/pull", "", "")
	if pull.Code != 200 || !strings.Contains(pull.Body.String(), "A.json") {
		t.Fatalf("pull=%d %s", pull.Code, pull.Body.String())
	}
}
