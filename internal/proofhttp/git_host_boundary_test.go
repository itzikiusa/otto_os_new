package proofhttp

import (
	"context"
	"otto/internal/auth"
	"strings"
	"testing"
)

func TestProofHTTPNeutralGitHostFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host := NewNeutralGitHost()
	if repos, err := host.ListWorkspaceRepos(ctx, "ws"); err != nil || len(repos) != 0 {
		t.Fatalf("expected empty neutral workspace repos, got repos=%v err=%v", repos, err)
	}
	if _, err := host.GetRepo(ctx, "repo-1"); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral GetRepo refusal, got %v", err)
	}
	if _, _, err := host.OpenRepoReader(ctx, t.TempDir(), true); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral OpenRepoReader refusal, got %v", err)
	}
	if _, err := host.FetchPRCIStatus(ctx, auth.Context{}, "repo-1", 7, true, nil); err == nil || !strings.Contains(err.Error(), "git runtime is not installed") {
		t.Fatalf("expected neutral FetchPRCIStatus refusal, got %v", err)
	}
}
