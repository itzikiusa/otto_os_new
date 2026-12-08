package automation

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestNeutralAutomationGitHostFailsClosedAndResearchModeWorksWithoutGit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := NewNeutralAutomationGitHost()
	wt := host.OpenWorktree(ctx, t.TempDir())
	defer wt.Close()
	if _, err := wt.ReadRawCapped(ctx, []string{"status"}, 1024); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral ReadRawCapped refusal, got %v", err)
	}
	if err := wt.WorktreeAdd(ctx, t.TempDir(), "b", "HEAD"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral WorktreeAdd refusal, got %v", err)
	}
	if err := wt.WorktreeAttach(ctx, t.TempDir(), "b"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral WorktreeAttach refusal, got %v", err)
	}

	// Research-mode ProvisionGoalWorktree creates private scratch without touching Git.
	dataDir := t.TempDir()
	got, err := ProvisionGoalWorktree(ctx, dataDir, GoalLoop{
		ID:     "loop-research",
		Config: GoalLoopConfig{Mode: "research"},
	})
	if err != nil {
		t.Fatalf("research-mode ProvisionGoalWorktree failed: %v", err)
	}
	if info, err := os.Stat(got.Path); err != nil || !info.IsDir() {
		t.Fatalf("expected research scratch dir %s, err=%v", got.Path, err)
	}
}
