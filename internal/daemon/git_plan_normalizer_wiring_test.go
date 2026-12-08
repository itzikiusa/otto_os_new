//go:build !otto_git_plugin_only

package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOptionalGitPlanNormalizerFromEnvFeatureGatedAndExecutableOnly(t *testing.T) {
	// Default / unset env returns nil (built-in daemon normalizer only).
	t.Setenv("OTTO_GIT_PLAN_WORKER_BIN", "")
	if got := optionalGitPlanNormalizerFromEnv(); got != nil {
		t.Fatalf("expected nil normalizer when env unset, got %#v", got)
	}

	// Non-existent path returns nil safely (never fails daemon boot).
	t.Setenv("OTTO_GIT_PLAN_WORKER_BIN", filepath.Join(t.TempDir(), "missing-worker"))
	if got := optionalGitPlanNormalizerFromEnv(); got != nil {
		t.Fatalf("expected nil normalizer for missing binary, got %#v", got)
	}

	// Regular executable file opts into ProtocolGitPlanNormalizer with minimal scrubbed command only.
	bin := filepath.Join(t.TempDir(), "fake-git-plan-worker")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTTO_GIT_PLAN_WORKER_BIN", bin)
	got := optionalGitPlanNormalizerFromEnv()
	if got == nil {
		t.Fatal("expected non-nil ProtocolGitPlanNormalizer for explicit executable opt-in")
	}
}
