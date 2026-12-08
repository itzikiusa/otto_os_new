package githttp

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/gitcmd"
)

func TestCollectionHTTPSyncRetryKeepsBranchCommitAndUserIndex(t *testing.T) {
	f := fixtureHTTP(t)
	repo := register(t, f)
	fixtureGit(t, f.root, "commit", "--allow-empty", "-m", "initial")
	startBranch := collectionRetryGitOutput(t, f.root, "branch", "--show-current")
	startHead := collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD")
	remote := filepath.Join(t.TempDir(), "collections.git")
	fixtureGit(t, f.root, "remote", "add", "origin", remote)
	if err := os.WriteFile(filepath.Join(f.root, "user-work.txt"), []byte("private staged work"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "user-work.txt")

	const branch = "api-collections-retry"
	base := "/api/v1/repos/" + repo.ID + "/api-collections"
	payload := `{"files":[{"name":"A","content":"first fixture collection"}],"message":"Export API collections","branch":"api-collections-retry"}`
	forbidden := request(t, f, http.MethodPost, base+"/push", payload, "other")
	if forbidden.Code != http.StatusForbidden || collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD") != startHead {
		t.Fatalf("denied push altered authorization or HEAD: %d %s", forbidden.Code, forbidden.Body.String())
	}
	if _, err := os.Stat(filepath.Join(f.root, "collections", "A.json")); !os.IsNotExist(err) {
		t.Fatal("denied push materialized a collection")
	}

	// The remote is a missing path on the local filesystem. The first approved
	// invocation reaches the existing push behavior after landing exactly one
	// collection commit. The retry below is a separate ordinary user action.
	initial := request(t, f, http.MethodPost, base+"/push", payload, "")
	if initial.Code < 400 {
		t.Fatalf("missing local remote returned %d %s", initial.Code, initial.Body.String())
	}
	local := collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD")
	if local == startHead || collectionRetryGitOutput(t, f.root, "branch", "--show-current") != branch ||
		collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD^") != startHead {
		t.Fatalf("failed push did not leave a single commit on the requested branch: status=%d body=%s", initial.Code, initial.Body.String())
	}
	if got := collectionRetryGitOutput(t, f.root, "show", "HEAD:collections/A.json"); got != "first fixture collection" {
		t.Fatalf("collection snapshot = %q", got)
	}

	// Reopen the already-created branch from another branch, then exercise
	// the existing-branch and already-committed paths in the same retry.
	if err := os.Mkdir(remote, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, remote, "init", "--bare")
	fixtureGit(t, f.root, "checkout", startBranch)
	retry := request(t, f, http.MethodPost, base+"/push", payload, "")
	if retry.Code != http.StatusOK {
		t.Fatalf("collection retry=%d %s", retry.Code, retry.Body.String())
	}
	var result struct {
		Commit string `json:"commit"`
		Files  int    `json:"files"`
	}
	if err := json.Unmarshal(retry.Body.Bytes(), &result); err != nil || result.Commit != local || result.Files != 1 {
		t.Fatalf("retry did not reuse the earlier commit: result=%+v err=%v", result, err)
	}
	if collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD") != local ||
		collectionRetryGitOutput(t, remote, "rev-parse", "refs/heads/"+branch) != local {
		t.Fatal("retry created a duplicate commit or pushed a different tip")
	}

	// Reusing a branch must still commit genuine collection changes.
	update := request(t, f, http.MethodPost, base+"/push",
		`{"files":[{"name":"A","content":"updated fixture collection"}],"message":"Refresh API collections","branch":"api-collections-retry"}`, "")
	if update.Code != http.StatusOK {
		t.Fatalf("changed collection push=%d %s", update.Code, update.Body.String())
	}
	updated := collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD")
	if updated == local || collectionRetryGitOutput(t, f.root, "rev-parse", "HEAD^") != local ||
		collectionRetryGitOutput(t, remote, "rev-parse", "refs/heads/"+branch) != updated ||
		collectionRetryGitOutput(t, remote, "show", updated+":collections/A.json") != "updated fixture collection" {
		t.Fatal("changed collection did not create and push one incremental commit")
	}
	if got := collectionRetryGitOutput(t, f.root, "diff", "--cached", "--name-only"); got != "user-work.txt" {
		t.Fatalf("collection push changed the user's unrelated staged work: %q", got)
	}
	pull := request(t, f, http.MethodPost, base+"/pull", "{}", "")
	if pull.Code != http.StatusOK {
		t.Fatalf("collection pull=%d %s", pull.Code, pull.Body.String())
	}
	var pulled struct {
		Files []struct{ Name, Content string }
	}
	if err := json.Unmarshal(pull.Body.Bytes(), &pulled); err != nil || len(pulled.Files) != 1 ||
		pulled.Files[0].Name != "A.json" || pulled.Files[0].Content != "updated fixture collection" {
		t.Fatalf("pull did not reopen the exact pushed file: %+v err=%v", pulled, err)
	}
}

func collectionRetryGitOutput(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}
