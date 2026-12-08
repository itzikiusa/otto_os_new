package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeCreateOptionalPlanSeamDeclineAndWorkerSlug(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "base.txt", "base\n")
	commitFixture(t, git, "base.txt")

	// Declining worker seam falls back transparently to daemon normalization.
	decliner := &stubPlanSeam{handled: false}
	gDecline := New(root, Options{Environment: git.options.Environment, PlanNormalizer: decliner})
	defer gDecline.Close()
	wt1, err := gDecline.WorktreeCreate(ctx, "feat/decline-case", nil)
	if err != nil {
		t.Fatalf("decline create failed: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(wt1.Path) })
	if !strings.HasSuffix(filepath.Base(wt1.Path), "-feat-decline-case") {
		t.Fatalf("unexpected fallback path: %s", wt1.Path)
	}

	// Handling worker seam supplies pure normalized slug while daemon owns git execution.
	worker := &stubPlanSeam{
		handled: true,
		out:     GitPlanNormalized{BranchName: "feat/worker-case", BaseRef: "HEAD", WorktreeSlug: "custom-slug", NormalizedBy: "worker"},
	}
	gWorker := New(root, Options{Environment: git.options.Environment, PlanNormalizer: worker})
	defer gWorker.Close()
	wt2, err := gWorker.WorktreeCreate(ctx, " feat/worker-case ", nil)
	if err != nil {
		t.Fatalf("worker create failed: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(wt2.Path) })
	if !strings.HasSuffix(filepath.Base(wt2.Path), "-custom-slug") {
		t.Fatalf("unexpected worker path: %s", wt2.Path)
	}
}
