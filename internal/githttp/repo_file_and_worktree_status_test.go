package githttp

import (
	"encoding/json"
	"net/url"
	"os"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func fileTestGitOut(t *testing.T, root string, args ...string) string {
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

func TestRepoFileNormalRouteTextBinaryRenameAndGuards(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "hello.txt"), []byte("version-1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, "bin.dat"), []byte{'P', 'N', 'G', 0, 1, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "hello.txt", "bin.dat")
	fixtureGit(t, f.root, "commit", "-m", "initial")
	v1 := fileTestGitOut(t, f.root, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(f.root, "hello.txt"), []byte("version-2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "hello.txt")
	fixtureGit(t, f.root, "commit", "-m", "update")

	// Default rev (HEAD) reads text file.
	res := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?path=hello.txt", "", "")
	if res.Code != 200 {
		t.Fatalf("file HEAD=%d %s", res.Code, res.Body.String())
	}
	var got gitservice.RepoFileResp
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Exists || got.Binary || got.Truncated || got.Content == nil || *got.Content != "version-2\n" {
		t.Fatalf("unexpected HEAD file: %+v", got)
	}

	// Explicit rev reads earlier commit.
	res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?path=hello.txt&rev="+url.QueryEscape(v1), "", "")
	if res.Code != 200 {
		t.Fatalf("file v1=%d %s", res.Code, res.Body.String())
	}
	got = gitservice.RepoFileResp{}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Exists || got.Content == nil || *got.Content != "version-1\n" {
		t.Fatalf("unexpected v1 file: %+v", got)
	}

	// Binary blob sets binary=true and content=null.
	res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?path=bin.dat", "", "")
	if res.Code != 200 {
		t.Fatalf("binary=%d %s", res.Code, res.Body.String())
	}
	got = gitservice.RepoFileResp{}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Exists || !got.Binary || got.Content != nil {
		t.Fatalf("unexpected binary file: %+v", got)
	}

	// Missing file returns exists=false with 200.
	res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?path=absent.txt", "", "")
	if res.Code != 200 {
		t.Fatalf("missing=%d %s", res.Code, res.Body.String())
	}
	got = gitservice.RepoFileResp{}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Exists || got.Content != nil || got.Binary {
		t.Fatalf("unexpected missing file: %+v", got)
	}

	// Staged rename resolves original HEAD content under new path.
	fixtureGit(t, f.root, "mv", "hello.txt", "renamed.txt")
	res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?path=renamed.txt", "", "")
	if res.Code != 200 {
		t.Fatalf("renamed=%d %s", res.Code, res.Body.String())
	}
	got = gitservice.RepoFileResp{}
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Exists || got.Content == nil || *got.Content != "version-2\n" {
		t.Fatalf("unexpected renamed fallback: %+v", got)
	}

	// Traversal, option-like paths, and invalid revs are rejected with 400.
	for _, q := range []string{"path=../escape", "path=-flag", "path=hello.txt&rev=-bad", "path=hello.txt&rev=HEAD:bad"} {
		res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?"+q, "", "")
		if res.Code != 400 {
			t.Fatalf("guard %s expected 400 got %d %s", q, res.Code, res.Body.String())
		}
	}

	// Non-owner is denied.
	res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/file?path=hello.txt", "", "other")
	if res.Code != 403 && res.Code != 404 {
		t.Fatalf("non-owner expected 403/404 got %d %s", res.Code, res.Body.String())
	}
}

func TestWorktreeStatusNormalRouteInspectsCleanDirtyAndErrors(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "base.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")

	linked := filepath.Join(t.TempDir(), "wt-linked")
	fixtureGit(t, f.root, "worktree", "add", "-b", "wt-feat", linked, "main")

	// Clean linked worktree has dirty_known=true, dirty=false, no risks.
	res := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/worktrees/status?path="+url.QueryEscape(linked), "", "")
	if res.Code != 200 {
		t.Fatalf("clean wt status=%d %s", res.Code, res.Body.String())
	}
	var wt gitservice.WorktreeInfo
	if err := json.Unmarshal(res.Body.Bytes(), &wt); err != nil {
		t.Fatal(err)
	}
	if wt.IsMain || !wt.DirtyKnown || wt.Dirty || wt.Changes != 0 || wt.Untracked != 0 || len(wt.Risks) != 0 {
		t.Fatalf("unexpected clean wt: %+v", wt)
	}
	if wt.Branch == nil || *wt.Branch != "wt-feat" {
		t.Fatalf("unexpected branch: %+v", wt.Branch)
	}

	// Dirty linked worktree reports changes + untracked + plain-language risks.
	if err := os.WriteFile(filepath.Join(linked, "base.txt"), []byte("edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(linked, "scratch.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	res = request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/worktrees/status?path="+url.QueryEscape(linked), "", "")
	if res.Code != 200 {
		t.Fatalf("dirty wt status=%d %s", res.Code, res.Body.String())
	}
	wt = gitservice.WorktreeInfo{}
	if err := json.Unmarshal(res.Body.Bytes(), &wt); err != nil {
		t.Fatal(err)
	}
	if !wt.DirtyKnown || !wt.Dirty || wt.Changes != 1 || wt.Untracked != 1 || len(wt.Risks) < 2 {
		t.Fatalf("unexpected dirty wt: %+v", wt)
	}

	// Unknown path returns 400; empty path returns 400; non-owner denied.
	if bad := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/worktrees/status?path="+url.QueryEscape(filepath.Join(t.TempDir(), "nope")), "", ""); bad.Code != 400 {
		t.Fatalf("unknown path=%d %s", bad.Code, bad.Body.String())
	}
	if empty := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/worktrees/status", "", ""); empty.Code != 400 {
		t.Fatalf("empty path=%d %s", empty.Code, empty.Body.String())
	}
	if denied := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/worktrees/status?path="+url.QueryEscape(linked), "", "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner=%d %s", denied.Code, denied.Body.String())
	}
}
