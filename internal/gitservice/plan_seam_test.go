package gitservice

import (
	"context"
	"errors"
	"testing"
)

type stubPlanSeam struct {
	out     GitPlanNormalized
	handled bool
	err     error
	seen    GitPlanInput
}

func (s *stubPlanSeam) NormalizePlan(_ context.Context, in GitPlanInput) (GitPlanNormalized, bool, error) {
	s.seen = in
	return s.out, s.handled, s.err
}

func TestOptionalGitPlanNormalizerSeamOmitsCredentialsAndFallsBackCleanly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	in := GitPlanInput{BranchName: " feat/user/42 ", BaseRef: " main ", TagName: " v1.0.0 "}

	// Nil seam falls back to daemon normalizer.
	builtin := NormalizeGitPlanWithOptionalSeam(ctx, nil, in)
	if builtin.NormalizedBy != "daemon" || builtin.BranchName != "feat/user/42" || builtin.BaseRef != "main" || builtin.WorktreeSlug != "feat-user-42" {
		t.Fatalf("unexpected builtin normalization: %+v", builtin)
	}

	// Clean worker decline falls back to daemon normalizer with identical result.
	decliner := &stubPlanSeam{handled: false}
	dec := NormalizeGitPlanWithOptionalSeam(ctx, decliner, in)
	if dec != builtin {
		t.Fatalf("decline mismatch: got %+v want %+v", dec, builtin)
	}

	// Worker error falls back safely without failing the daemon operation.
	errored := &stubPlanSeam{err: errors.New("worker unavailable")}
	errRes := NormalizeGitPlanWithOptionalSeam(ctx, errored, in)
	if errRes != builtin {
		t.Fatalf("error fallback mismatch: got %+v want %+v", errRes, builtin)
	}

	// Handled worker result is accepted and attributed to worker.
	worker := &stubPlanSeam{
		handled: true,
		out:     GitPlanNormalized{BranchName: "feat/user/42", BaseRef: "main", TagName: "v1.0.0", WorktreeSlug: "feat-user-42"},
	}
	got := NormalizeGitPlanWithOptionalSeam(ctx, worker, in)
	if got.NormalizedBy != "worker" || got.WorktreeSlug != "feat-user-42" {
		t.Fatalf("unexpected worker normalization: %+v", got)
	}
}
