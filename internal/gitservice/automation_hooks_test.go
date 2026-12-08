package gitservice

import (
	"context"
	"os"
	"testing"
)

func TestWorktreeHooksSkippedDelegatesActualOwnedConfigProbe(t *testing.T) {
	if os.Getenv("OTTO_WORKFLOW_GIT_NATIVE") != "1" {
		t.Skip("coordinator-only private Git fixture")
	}
	g, root := fixture(t)
	if g.WorktreeHooksSkipped(context.Background()) {
		t.Fatal("missing hooks path reported")
	}
	fixtureGit(t, root, "config", "core.hooksPath", ".hooks")
	if !g.WorktreeHooksSkipped(context.Background()) {
		t.Fatal("owned in-tree hooks path not reported")
	}
}
