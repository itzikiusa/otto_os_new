package prdraft

import (
	"context"
	"os"
	"otto/internal/contextengine"
	"otto/internal/gitcmd"
	"otto/internal/gitservice"
	"otto/internal/skillinline"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildForRepoRejectsMissingActualDependencies(t *testing.T) {
	if _, e := BuildForRepo(context.Background(), nil, nil, nil, nil); e == nil {
		t.Fatal("missing actual Git/skill resolver accepted")
	}
}
func TestBuildForRepoActualPrivateGitPrompt(t *testing.T) {
	if os.Getenv("OTTO_WORKFLOW_GIT_NATIVE") != "1" {
		t.Skip("coordinator-only disposable real Git fixture")
	}
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		c := gitcmd.HardenedStdCommand(args...)
		gitcmd.TestHermetic(c)
		c.Dir = root
		c.Env = append(c.Env, "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_CONFIG_NOSYSTEM=1")
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatal(args, string(b), e)
		}
		return strings.TrimSpace(string(b))
	}
	write := func(name, text string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	git("init", "-b", "main")
	write("seed.txt", "seed\n")
	git("add", ".")
	git("commit", "-m", "seed")
	git("checkout", "-b", "feature/AB-1")
	write("feature.txt", "feature work\n")
	git("add", ".")
	git("commit", "-m", "feature")
	git("checkout", "main")
	git("checkout", "-b", "develop")
	write("develop.txt", "develop work\n")
	git("add", ".")
	git("commit", "-m", "develop")
	write("seed.txt", "dirty work\n")
	g := gitservice.New(root, gitservice.Options{Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	defer g.Close()
	reader := localGitDraftReader{g: g}
	skills, e := skillinline.New(contextengine.NewLibrary(t.TempDir()), t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	base, head := "main", "feature/AB-1"
	result, e := BuildForRepo(context.Background(), reader, &base, &head, skills)
	if e != nil || result.SourceBranch != head || result.TargetBranch != "main" {
		t.Fatal(result, e)
	}
	_, diff, ok := strings.Cut(result.Text, "DIFF:\n")
	if !ok || !strings.Contains(diff, "feature.txt") || strings.Contains(diff, "develop.txt") || strings.Contains(diff, "dirty work") {
		t.Fatal(diff)
	}
	result, e = BuildForRepo(context.Background(), reader, &base, nil, skills)
	if e != nil || result.SourceBranch != "develop" || !strings.Contains(result.Text, "dirty work") {
		t.Fatal(result, e)
	}
	head = "main"
	_, e = BuildForRepo(context.Background(), reader, &base, &head, skills)
	if e == nil || !strings.Contains(e.Error(), "no changes between 'main' and 'main'") {
		t.Fatal(e)
	}
	git("checkout", "main")
	write("seed.txt", "uncommitted only\n")
	_, e = BuildForRepo(context.Background(), reader, &base, &head, skills)
	if e == nil || !strings.Contains(e.Error(), "your changes are not committed yet") {
		t.Fatal(e)
	}
}

type localGitDraftReader struct {
	g *gitservice.LocalGit
}

func (r localGitDraftReader) CurrentBranch(ctx context.Context) (string, error) {
	return r.g.CurrentBranch(ctx)
}
func (r localGitDraftReader) ResolveBase(ctx context.Context, want *string) (ResolvedBase, error) {
	b, err := r.g.ResolveBase(ctx, want)
	if err != nil {
		return ResolvedBase{}, err
	}
	return ResolvedBase{Branch: b.Branch, DiffRef: b.DiffRef}, nil
}
func (r localGitDraftReader) RangeDiffTextCapped(ctx context.Context, base, head string, maximum int) (string, bool, error) {
	return r.g.RangeDiffTextCapped(ctx, base, head, maximum)
}
func (r localGitDraftReader) DiffTextCapped(ctx context.Context, base *string, maximum int) (string, bool, error) {
	return r.g.DiffTextCapped(ctx, base, maximum)
}
func (r localGitDraftReader) HasUncommittedChanges(ctx context.Context) (bool, error) {
	st, err := r.g.Status(ctx)
	if err != nil {
		return false, err
	}
	return len(st.Changes) > 0, nil
}
