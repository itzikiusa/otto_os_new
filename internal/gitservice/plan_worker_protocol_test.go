package gitservice

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
)

// TestHelperProcessGitPlanWorker acts as an isolated child worker binary when
// GO_WANT_GIT_PLAN_HELPER=1 is set in its scrubbed environment.
func TestHelperProcessGitPlanWorker(t *testing.T) {
	mode := os.Getenv("GO_WANT_GIT_PLAN_HELPER")
	if mode == "" {
		return
	}
	// Verify scrubbed environment never leaked daemon secrets.
	if os.Getenv("OTTO_SYNTHETIC_SECRET") != "" {
		os.Exit(99)
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(2)
	}
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "token") {
		os.Exit(98)
	}
	var req planWorkerRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.Op != "git.plan.normalize" {
		os.Exit(3)
	}
	var resp planWorkerResponse
	if mode == "handle" {
		resp = planWorkerResponse{
			Handled: true,
			Plan: GitPlanNormalized{
				BranchName:   strings.TrimSpace(req.Input.BranchName),
				BaseRef:      strings.TrimSpace(req.Input.BaseRef),
				TagName:      strings.TrimSpace(req.Input.TagName),
				WorktreeSlug: "worker-proc-slug",
				NormalizedBy: "worker",
			},
		}
	} else {
		resp = planWorkerResponse{Handled: false}
	}
	_ = json.NewEncoder(os.Stdout).Encode(resp)
	os.Exit(0)
}

func TestProtocolGitPlanNormalizerProcessLaunchDeclineAndZeroCredentials(t *testing.T) {
	t.Setenv("OTTO_SYNTHETIC_SECRET", "must-never-cross-ipc")
	ctx := context.Background()
	in := GitPlanInput{BranchName: " feat/proc-test ", BaseRef: " main "}

	// 1. Subprocess worker handles request cleanly with zero leaked env/credentials.
	handleAdapter := &ProtocolGitPlanNormalizer{
		Command: []string{os.Args[0], "-test.run=^TestHelperProcessGitPlanWorker$"},
		Env:     []string{"GO_WANT_GIT_PLAN_HELPER=handle"},
	}
	got := NormalizeGitPlanWithOptionalSeam(ctx, handleAdapter, in)
	if got.NormalizedBy != "worker" || got.WorktreeSlug != "worker-proc-slug" || got.BranchName != "feat/proc-test" {
		t.Fatalf("unexpected subprocess worker result: %+v", got)
	}

	// 2. Subprocess worker declines cleanly -> transparent daemon fallback.
	declineAdapter := &ProtocolGitPlanNormalizer{
		Command: []string{os.Args[0], "-test.run=^TestHelperProcessGitPlanWorker$"},
		Env:     []string{"GO_WANT_GIT_PLAN_HELPER=decline"},
	}
	dec := NormalizeGitPlanWithOptionalSeam(ctx, declineAdapter, in)
	if dec.NormalizedBy != "daemon" || dec.WorktreeSlug != "feat-proc-test" {
		t.Fatalf("unexpected decline fallback result: %+v", dec)
	}
}
