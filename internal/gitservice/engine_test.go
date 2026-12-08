package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEngineBaseReviewAndAutomationHelpersUseActualRepo(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "seed", "one\n")
	fixtureGit(t, root, "add", "seed")
	fixtureGit(t, root, "commit", "-m", "one")
	fixtureGit(t, root, "checkout", "-b", "feature")
	writeFixture(t, root, "branch.txt", "mine\n")
	fixtureGit(t, root, "add", "branch.txt")
	fixtureGit(t, root, "commit", "-m", "branch")
	fixtureGit(t, root, "checkout", "main")
	writeFixture(t, root, "main.txt", "later\n")
	fixtureGit(t, root, "add", "main.txt")
	fixtureGit(t, root, "commit", "-m", "main")
	fixtureGit(t, root, "checkout", "feature")
	wanted := "feature"
	base, err := git.ResolveBase(ctx, &wanted)
	if err != nil || base.Branch != "main" {
		t.Fatalf("base %+v %v", base, err)
	}
	raw, err := git.DiffTextAgainst(ctx, base.DiffRef)
	if err != nil || !strings.Contains(raw, "branch.txt") || strings.Contains(raw, "main.txt") {
		t.Fatalf("merge-base %v %s", err, raw)
	}
	files, err := git.ChangedFiles(ctx, "main")
	if err != nil || len(files) != 1 || files[0] != "branch.txt" {
		t.Fatalf("files %v %v", files, err)
	}
	writeFixture(t, root, "untracked.txt", "new\n")
	review, err := git.ReviewDiffText(ctx, "main")
	if err != nil || !strings.Contains(review, "+new") {
		t.Fatalf("review %v %s", err, review)
	}
	prefix, cut, err := git.DiffTextCapped(ctx, &base.DiffRef, 16)
	if err != nil || !cut || len(prefix) > 16 {
		t.Fatalf("prefix %q %v %v", prefix, cut, err)
	}
	for _, name := range []string{".mcp.json", ".agents/mcp_config.json", ".grok/config.toml", ".env", ".env.production", "nested/.DS_Store"} {
		writeFixture(t, root, name, "not product\n")
	}
	sha, err := git.CommitAllIfDirty(ctx, "fixture automation")
	if err != nil || sha == nil {
		t.Fatalf("commitall %v %v", sha, err)
	}
	staged := fixtureGit(t, root, "show", "--format=", "--name-only", "HEAD")
	if staged != "untracked.txt" {
		t.Fatalf("swept launcher/secrets %s", staged)
	}
	none, err := git.CommitAllIfDirty(ctx, "nothing")
	if err != nil || none != nil {
		t.Fatal(none, err)
	}
	if _, err := os.Stat(filepath.Join(root, ".env")); err != nil {
		t.Fatal("deleted exclusion")
	}
}
func TestEnginePRReviewRefsFetchRealPrivateForgeRefs(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "a", "one\n")
	fixtureGit(t, root, "add", "a")
	fixtureGit(t, root, "commit", "-m", "one")
	head := fixtureGit(t, root, "rev-parse", "HEAD")
	bare := t.TempDir()
	fixtureGit(t, bare, "init", "--bare")
	fixtureGit(t, root, "remote", "add", "origin", bare)
	fixtureGit(t, root, "push", "origin", "HEAD:refs/pull/7/head")
	ref, err := git.FetchPRHead(ctx, 7, &head, nil)
	if err != nil || ref != "refs/otto/pr-review/7-"+head[:12] {
		t.Fatalf("fetch %s %v", ref, err)
	}
	if fixtureGit(t, root, "rev-parse", ref) != head {
		t.Fatal("wrong fetched object")
	}
	if err := git.DeletePRReviewRef(ctx, "refs/heads/main"); err == nil {
		t.Fatal("accepted user ref deletion")
	}
	if err := git.DeletePRReviewRef(ctx, ref); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	_, err = git.FetchPRHead(ctx, 8, nil, nil)
	if err == nil || strings.Contains(err.Error(), "no pull/merge-request ref") {
		t.Fatalf("lost fetch failure %v", err)
	}
}
func TestEngineReviewMarksLargeUntrackedAndBaseFallbackEdges(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "seed", "one\n")
	fixtureGit(t, root, "add", "seed")
	fixtureGit(t, root, "commit", "-m", "one")
	fixtureGit(t, root, "branch", "-m", "main", "master")
	wanted := "main"
	base, err := git.ResolveBase(ctx, &wanted)
	if err != nil || base.Branch != "master" {
		t.Fatal(base, err)
	}
	head := fixtureGit(t, root, "rev-parse", "HEAD")
	base, err = git.ResolveBase(ctx, &head)
	if err != nil || base.DiffRef != head {
		t.Fatal(base, err)
	}
	writeFixture(t, root, "large.txt", strings.Repeat("0123456789abcdef0123456789abcdef\n", 100000))
	writeFixture(t, root, "small.rs", "fn fixture() {}\n")
	review, err := git.ReviewDiffText(ctx, "master")
	if err != nil || len(review) >= 2<<20 || !strings.Contains(review, "+fn fixture() {}") || !strings.Contains(review, UntrackedOmittedMarker+"untracked file clipped") {
		t.Fatalf("review bytes%d error%v", len(review), err)
	}
	zero, cut, err := git.DiffTextCapped(ctx, nil, 0)
	if err != nil || zero != "" || cut {
		t.Fatalf("empty working diff zero %q %v %v", zero, cut, err)
	}
	writeFixture(t, root, "seed", "modified\n")
	zero, cut, err = git.DiffTextCapped(ctx, nil, 0)
	if err != nil || zero != "" || !cut {
		t.Fatalf("nonempty zero %q %v %v", zero, cut, err)
	}
	fixtureGit(t, root, "checkout", "-b", "topic")
	writeFixture(t, root, "branch", "two\n")
	fixtureGit(t, root, "add", "branch")
	fixtureGit(t, root, "commit", "-m", "branch")
	tip := fixtureGit(t, root, "rev-parse", "HEAD")
	fixtureGit(t, root, "checkout", "--detach", tip)
	wanted = "topic"
	base, err = git.ResolveBase(ctx, &wanted)
	if err != nil || base.Branch != "master" {
		t.Fatal("detached head false pass", base, err)
	}
}
func TestEngineAutomationUsesNoninteractiveEnvironmentAndOwnedLifetime(t *testing.T) {
	t.Parallel()
	_, root := fixture(t)
	binary := filepath.Join(t.TempDir(), "git-fixture")
	script := "#!/bin/sh\nprintf '%s\\n%s\\n' \"$GIT_EDITOR\" \"$GIT_SSH_COMMAND\"\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: binary})
	defer git.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out, err := git.RunAutomation(ctx, []string{"status"}, false)
	if err != nil || out != "true\nssh -o BatchMode=yes\n" {
		t.Fatalf("automation %q %v", out, err)
	}
}
