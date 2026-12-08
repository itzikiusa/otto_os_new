package prdraft

import (
	"context"
	"otto/internal/contextengine"
	"otto/internal/skillinline"
	"strings"
	"testing"
)

type fakePRDraftReader struct {
	current     string
	base        ResolvedBase
	rangeDiff   string
	treeDiff    string
	uncommitted bool
}

func (f *fakePRDraftReader) CurrentBranch(context.Context) (string, error) {
	return f.current, nil
}
func (f *fakePRDraftReader) ResolveBase(context.Context, *string) (ResolvedBase, error) {
	return f.base, nil
}
func (f *fakePRDraftReader) RangeDiffTextCapped(context.Context, string, string, int) (string, bool, error) {
	return f.rangeDiff, false, nil
}
func (f *fakePRDraftReader) DiffTextCapped(context.Context, *string, int) (string, bool, error) {
	return f.treeDiff, false, nil
}
func (f *fakePRDraftReader) HasUncommittedChanges(context.Context) (bool, error) {
	return f.uncommitted, nil
}

func TestBuildForRepoBoundaryWithoutGitService(t *testing.T) {
	t.Parallel()
	skills, err := skillinline.New(contextengine.NewLibrary(t.TempDir()), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var typedNil *fakePRDraftReader
	if _, err := BuildForRepo(context.Background(), typedNil, nil, nil, skills); err == nil {
		t.Fatal("typed-nil RepoReader must be rejected")
	}

	base, head := "main", "feature/OTTO-42"
	reader := &fakePRDraftReader{
		current:   "develop",
		base:      ResolvedBase{Branch: "main", DiffRef: "origin/main"},
		rangeDiff: "diff --git a/a.go b/a.go\n+committed\n",
		treeDiff:  "diff --git a/b.go b/b.go\n+working-tree\n",
	}
	got, err := BuildForRepo(context.Background(), reader, &base, &head, skills)
	if err != nil || got.SourceBranch != head || got.TargetBranch != "main" || !strings.Contains(got.Text, "+committed") || strings.Contains(got.Text, "+working-tree") {
		t.Fatalf("unexpected named-head prompt: %+v err=%v", got, err)
	}
	got, err = BuildForRepo(context.Background(), reader, &base, nil, skills)
	if err != nil || got.SourceBranch != "develop" || !strings.Contains(got.Text, "+working-tree") {
		t.Fatalf("unexpected working-tree prompt: %+v err=%v", got, err)
	}

	emptyClean := &fakePRDraftReader{current: "main", base: ResolvedBase{Branch: "main", DiffRef: "main"}}
	headMain := "main"
	if _, err := BuildForRepo(context.Background(), emptyClean, &base, &headMain, skills); err == nil || !strings.Contains(err.Error(), "no changes between 'main' and 'main'") {
		t.Fatalf("expected clean no-changes error, got %v", err)
	}
	emptyDirty := &fakePRDraftReader{current: "main", base: ResolvedBase{Branch: "main", DiffRef: "main"}, uncommitted: true}
	if _, err := BuildForRepo(context.Background(), emptyDirty, &base, &headMain, skills); err == nil || !strings.Contains(err.Error(), "your changes are not committed yet") {
		t.Fatalf("expected uncommitted-only error, got %v", err)
	}
}
