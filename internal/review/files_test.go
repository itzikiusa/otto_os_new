package review

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceOttoDirExcludedOnceMainAndLinked(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "r")
	must(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0700))
	ex := filepath.Join(repo, ".git", "info", "exclude")
	must(t, os.WriteFile(ex, []byte("*.log"), 0600))
	must(t, ExcludeOttoDir(repo))
	must(t, ExcludeOttoDir(repo))
	b, e := os.ReadFile(ex)
	must(t, e)
	if !strings.HasPrefix(string(b), "*.log\n") || strings.Count(string(b), "/.otto/") != 1 {
		t.Fatal(string(b))
	}
	wt := filepath.Join(root, "wt")
	gitdir := filepath.Join(repo, ".git", "worktrees", "wt")
	must(t, os.MkdirAll(gitdir, 0700))
	must(t, os.MkdirAll(wt, 0700))
	must(t, os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../.."), 0600))
	must(t, os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir), 0600))
	must(t, os.WriteFile(ex, nil, 0600))
	must(t, ExcludeOttoDir(wt))
	b, e = os.ReadFile(ex)
	must(t, e)
	if strings.Count(string(b), "/.otto/") != 1 {
		t.Fatal(string(b))
	}
}
func TestSourceExcludeKeepsUserBytesOnlyAppends(t *testing.T) {
	repo := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(repo, ".git", "info"), 0700))
	ex := filepath.Join(repo, ".git", "info", "exclude")
	original := []byte("*.log\n# caf\xe9\nbuild/")
	must(t, os.WriteFile(ex, original, 0600))
	must(t, ExcludeOttoDir(repo))
	must(t, ExcludeOttoDir(repo))
	b, e := os.ReadFile(ex)
	must(t, e)
	if !bytes.HasPrefix(b, original) || string(b[len(original):]) != "\n# Otto review notes (local only)\n/.otto/\n" {
		t.Fatal(b)
	}
	must(t, os.Remove(ex))
	must(t, ExcludeOttoDir(repo))
	b, e = os.ReadFile(ex)
	must(t, e)
	if string(b) != "# Otto review notes (local only)\n/.otto/\n" {
		t.Fatal(string(b))
	}
}
func TestAnchoredLinesCacheAndSourceSymlinks(t *testing.T) {
	repo := t.TempDir()
	file := filepath.Join(repo, "a.rs")
	must(t, os.WriteFile(file, []byte("one\r\ntwo\r"), 0600))
	cache := NewAnchorCache()
	line := AnchoredLineText(repo, "./a.rs", 2, cache)
	if line == nil || *line != "two\r" {
		t.Fatal(line)
	}
	must(t, os.WriteFile(file, []byte("changed"), 0600))
	line = AnchoredLineText(repo, "a.rs", 1, cache)
	if line == nil || *line != "one" {
		t.Fatal(line)
	}
	for _, p := range []string{"", "../secret", "a/../a.rs", file} {
		if AnchoredLineText(repo, p, 1, cache) != nil {
			t.Fatal(p)
		}
	}
	if AnchoredLineText(repo, "a.rs", 0, cache) != nil {
		t.Fatal("line0")
	}
	outside := filepath.Join(t.TempDir(), "owned.txt")
	must(t, os.WriteFile(outside, []byte("ordinary source symlink"), 0600))
	must(t, os.Symlink(outside, filepath.Join(repo, "link")))
	line = AnchoredLineText(repo, "link", 1, cache)
	if line == nil || *line != "ordinary source symlink" {
		t.Fatal(line)
	}
	must(t, AppendToReviewFile(repo, 7, Comment{Path: ptr("a.rs"), Line: ptr(uint32(2)), Severity: CommentBug, Body: "fix"}))
	must(t, AppendToReviewFile(repo, 7, Comment{Severity: CommentInfo, Body: "general"}))
	b, e := os.ReadFile(filepath.Join(repo, ".otto", "pr-7-review.md"))
	must(t, e)
	if string(b) != "# PR #7 Review\n\n- **[bug]** (`a.rs` line 2) fix\n- **[info]** general\n" {
		t.Fatal(string(b))
	}
}
func TestReviewFilePathsRetainOSParentResolution(t *testing.T) {
	root := t.TempDir()
	other := filepath.Join(root, "other")
	must(t, os.MkdirAll(filepath.Join(other, "nested"), 0700))
	must(t, os.MkdirAll(filepath.Join(other, ".git", "info"), 0700))
	must(t, os.Symlink(filepath.Join(other, "nested"), filepath.Join(root, "link")))
	repo := root + "/link/.."
	must(t, ExcludeOttoDir(repo))
	b, e := os.ReadFile(filepath.Join(other, ".git", "info", "exclude"))
	must(t, e)
	if !strings.Contains(string(b), "/.otto/") {
		t.Fatal(string(b))
	}
}
