package githttp

import (
	"encoding/json"
	"os"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func branchUpdateTestGitOut(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(cmd)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git%v=%v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestPushPreflightDetectsSecretControlPathAndCleanRepoNormalRoute(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, bare, "init", "--bare", "-b", "main")

	if err := os.WriteFile(filepath.Join(f.root, "README.md"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "README.md")
	fixtureGit(t, f.root, "commit", "-m", "initial")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	fixtureGit(t, f.root, "push", "-u", "origin", "main")

	// Clean synced branch passes preflight with 0 commits ahead.
	res := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/push/preflight", `{}`, "")
	if res.Code != 200 {
		t.Fatalf("clean preflight=%d %s", res.Code, res.Body.String())
	}
	var got gitservice.PushPreflightResp
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.CommitsAhead != 0 || len(got.Secrets) != 0 || len(got.ControlPaths) != 0 || len(got.LargeBlobs) != 0 {
		t.Fatalf("unexpected clean preflight: %+v", got)
	}

	// Outgoing commit with workflow control path + synthetic GitHub token + benign .env.example.
	fakeToken := "ghp_" + strings.Repeat("A", 36)
	if err := os.MkdirAll(filepath.Join(f.root, ".github", "workflows"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".github", "workflows", "ci.yml"), []byte("name: ci\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".env.example"), []byte("APP_ENV=local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "cfg.txt"), []byte("token=\""+fakeToken+"\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", ".github/workflows/ci.yml", ".env.example", "cfg.txt")
	fixtureGit(t, f.root, "commit", "-m", "outgoing findings")

	res = request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/push/preflight", `{}`, "")
	if res.Code != 200 {
		t.Fatalf("flagged preflight=%d %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), fakeToken) {
		t.Fatalf("preflight leaked raw secret value in response body: %s", res.Body.String())
	}
	got = gitservice.PushPreflightResp{}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.OK || got.CommitsAhead != 1 || len(got.Secrets) != 1 || len(got.ControlPaths) != 1 {
		t.Fatalf("unexpected flagged preflight: %+v", got)
	}
	if got.ControlPaths[0].Path != ".github/workflows/ci.yml" || got.Secrets[0].Path != "cfg.txt" {
		t.Fatalf("unexpected finding paths: control=%+v secrets=%+v", got.ControlPaths, got.Secrets)
	}

	// Missing explicit branch returns 400; non-owner denied.
	if bad := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/push/preflight", `{"branch":"no-such-branch"}`, ""); bad.Code != 400 {
		t.Fatalf("missing branch=%d %s", bad.Code, bad.Body.String())
	}
	if denied := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/push/preflight", `{}`, "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner=%d %s", denied.Code, denied.Body.String())
	}
}

func TestBranchUpdateToUpstreamNormalRouteBackupsAndGuards(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, bare, "init", "--bare", "-b", "main")

	if err := os.WriteFile(filepath.Join(f.root, "app.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "app.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	fixtureGit(t, f.root, "push", "-u", "origin", "main")

	// Create feature branch tracking origin/feature, then simulate remote force-push divergence.
	fixtureGit(t, f.root, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(f.root, "app.txt"), []byte("old-pr\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "app.txt")
	fixtureGit(t, f.root, "commit", "-m", "old PR commit")
	fixtureGit(t, f.root, "push", "-u", "origin", "feature")
	oldTip := branchUpdateTestGitOut(t, f.root, "rev-parse", "HEAD")

	// Push rewritten upstream commit from a peer clone, then fetch locally.
	peer := filepath.Join(t.TempDir(), "peer")
	fixtureGit(t, t.TempDir(), "clone", bare, peer)
	fixtureGit(t, peer, "config", "user.name", "Peer")
	fixtureGit(t, peer, "config", "user.email", "peer@example.invalid")
	fixtureGit(t, peer, "checkout", "feature")
	if err := os.WriteFile(filepath.Join(peer, "app.txt"), []byte("rewritten-pr\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, peer, "add", "app.txt")
	fixtureGit(t, peer, "commit", "--amend", "-m", "rewritten PR commit")
	fixtureGit(t, peer, "push", "--force", "origin", "feature")
	rewrittenTip := branchUpdateTestGitOut(t, peer, "rev-parse", "HEAD")
	fixtureGit(t, f.root, "fetch", "origin")

	// Stale ahead confirmation is rejected with 409 and leaves HEAD untouched.
	if stale := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch/update-to-upstream", `{"branch":"feature","ahead":0}`, ""); stale.Code != 409 {
		t.Fatalf("stale ahead=%d %s", stale.Code, stale.Body.String())
	}
	if cur := branchUpdateTestGitOut(t, f.root, "rev-parse", "HEAD"); cur != oldTip {
		t.Fatalf("stale ahead mutated HEAD: got %s want %s", cur, oldTip)
	}

	// Non-checked-out branch returns 409; invalid branch returns 400.
	if wrongBranch := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch/update-to-upstream", `{"branch":"main","ahead":0}`, ""); wrongBranch.Code != 409 {
		t.Fatalf("non-checked-out=%d %s", wrongBranch.Code, wrongBranch.Body.String())
	}
	if badBranch := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch/update-to-upstream", `{"branch":"-bad","ahead":1}`, ""); badBranch.Code != 400 {
		t.Fatalf("bad branch=%d %s", badBranch.Code, badBranch.Body.String())
	}

	// Uncommitted conflicting edit causes git reset --keep refusal (409) without moving HEAD.
	if err := os.WriteFile(filepath.Join(f.root, "app.txt"), []byte("local-dirty\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if dirty := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch/update-to-upstream", `{"branch":"feature","ahead":1}`, ""); dirty.Code != 409 {
		t.Fatalf("dirty conflict=%d %s", dirty.Code, dirty.Body.String())
	}
	fixtureGit(t, f.root, "checkout", "--", "app.txt")

	// Confirmed ahead=1 moves feature to origin/feature and retains backup at oldTip.
	res := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch/update-to-upstream", `{"branch":"feature","ahead":1}`, "")
	if res.Code != 200 {
		t.Fatalf("update-to-upstream=%d %s", res.Code, res.Body.String())
	}
	var resp struct {
		Status gitservice.RepoStatus `json:"status"`
		Backup string                `json:"backup"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(resp.Backup, "otto-backup/feature-") {
		t.Fatalf("unexpected backup name: %q", resp.Backup)
	}
	if resp.Status.Branch != "feature" || resp.Status.Ahead != 0 || resp.Status.Behind != 0 {
		t.Fatalf("unexpected status after update: %+v", resp.Status)
	}
	if cur := branchUpdateTestGitOut(t, f.root, "rev-parse", "HEAD"); cur != rewrittenTip {
		t.Fatalf("HEAD=%s want %s", cur, rewrittenTip)
	}
	if backupTip := branchUpdateTestGitOut(t, f.root, "rev-parse", "refs/heads/"+resp.Backup); backupTip != oldTip {
		t.Fatalf("backup=%s want %s", backupTip, oldTip)
	}

	// Non-owner is denied.
	if denied := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch/update-to-upstream", `{"branch":"feature","ahead":0}`, "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner=%d %s", denied.Code, denied.Body.String())
	}
}
