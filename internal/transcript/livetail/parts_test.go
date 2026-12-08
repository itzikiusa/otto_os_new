package livetail

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func rows(s string) []string { return strings.Split(s, "\n") }
func TestSourceScreenParts(t *testing.T) {
	p := SplitScreen(rows("> hi\n\n⏺ working\n\n────────────────────────────\n❯ option 2, other services   \n────────────────────────────\n  ~ | Fable 5.1 | ▓▓░░ 11%\n  -- INSERT --  ▶▶ bypass permissions on"))
	if p.Draft != "⏺ working" || p.Input != "option 2, other services" || p.Status != "~ | Fable 5.1 | ▓▓░░ 11% · -- INSERT -- ▶▶ bypass permissions on" {
		t.Fatalf("%+v", p)
	}
	d := LiveDraft(rows("> go\n\n⏺ Bash(cargo test)\n  ⎿  Running… (7m 34s · timeout 10m)\n     (ctrl+b to run in background)\n\n  Tip: Use /clear to start fresh\n\n────────────────\n❯ "))
	if d != "⏺ Bash(cargo test)" {
		t.Fatal(d)
	}
	if LiveDraft(rows("> hi\n\n❯ ")) != "" || LiveDraft(rows("plain output\nmore")) != "plain output\nmore" {
		t.Fatal("empty/no box")
	}
}
func TestDraftUTF8TailBudget(t *testing.T) {
	d := LiveDraft([]string{strings.Repeat("界", 20000)})
	if !strings.HasPrefix(d, "…") || !utf8.ValidString(d) || len(d) > LiveCap+3 {
		t.Fatal(len(d))
	}
}
func TestGitHeadWithoutSubprocess(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	os.MkdirAll(filepath.Join(repo, ".git"), 0700)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/feat/x\n"), 0600)
	os.MkdirAll(filepath.Join(repo, "a", "b"), 0700)
	if p := GitBranch(filepath.Join(repo, "a", "b")); p == nil || *p != "feat/x" {
		t.Fatal(p)
	}
	wt := filepath.Join(dir, "wt")
	os.MkdirAll(wt, 0700)
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ../repo/.git\n"), 0600)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("0123456789abcdef\n"), 0600)
	if p := GitBranch(wt); p == nil || *p != "01234567" {
		t.Fatal(p)
	}
	os.WriteFile(filepath.Join(dir, ".git"), []byte("invalid gitdir fixture"), 0600)
	if GitBranch(dir) != nil {
		t.Fatal("invented branch")
	}
}
