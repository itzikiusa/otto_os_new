package runtime

import (
	"context"
	"strings"
	"testing"
)

func TestNeutralSwarmGitHostFailsClosedWithoutGitService(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	wt := NewNeutralSwarmGitHost().OpenWorktree(ctx, t.TempDir())
	defer wt.Close()
	if _, err := wt.CurrentBranch(ctx); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral CurrentBranch refusal, got %v", err)
	}
	if _, err := wt.WorktreeAddIfAbsent(ctx, t.TempDir(), "b", "main"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral WorktreeAddIfAbsent refusal, got %v", err)
	}
	if _, err := wt.MergeCommit(ctx, "a", "b"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral MergeCommit refusal, got %v", err)
	}
	if _, err := wt.ChangedFiles(ctx, "main"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral ChangedFiles refusal, got %v", err)
	}
}
