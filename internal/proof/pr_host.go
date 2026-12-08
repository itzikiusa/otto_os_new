//go:build !otto_git_plugin_only

package proof

import (
	"context"
	"fmt"
	"os"
	"strings"

	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/orderedjson"
)

var _ gitservice.PRProofHost = (*Service)(nil)

// CheckPRAllowed is the source generic PR gate. It deliberately uses cached
// status, ignores workspace, and permits unknown packs/read failures. Host Git
// authorization occurs before this boundary; this is not a workspace ACL.
func (s *Service) CheckPRAllowed(ctx context.Context, _ string, req gitservice.CreatePrRequest) error {
	if req.ProofPackID == nil {
		return nil
	}
	value := os.Getenv("OTTO_PROOF_REQUIRE_PR")
	if value == "0" || (len(value) == 5 && strings.EqualFold(value, "false")) {
		return nil
	}
	pack, err := s.repo.GetPack(ctx, *req.ProofPackID)
	if err != nil {
		return nil
	}
	allow := req.AllowUnproven != nil && *req.AllowUnproven
	if PRShouldBlock(pack.Status, allow) {
		return core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("proof pack %s is '%s', not passed — provide evidence or open with allow_unproven to override", pack.ID, pack.Status)}
	}
	if pack.Status != StatusPassed && pack.Status != StatusWaived {
		metadata := orderedjson.New()
		metadata.Set("override", true)
		metadata.Set("kind", "pr_override")
		content := "A pull request was opened despite an unproven proof pack (explicit override)."
		_, _ = s.AddContentArtifact(ctx, pack, ArtifactApproval, "PR opened over unproven proof", &content, nil, ArtifactPassed, metadata, "otto")
		_, _ = s.RecomputeAndEmit(ctx, pack.ID)
	}
	return nil
}

// AfterPRCreated borrows the source pack and performs each capture independently
// and best effort: a failed association/capture cannot fail a created PR.
func (s *Service) AfterPRCreated(ctx context.Context, repo gitservice.Repo, number uint64, req gitservice.CreatePrRequest, ci gitservice.CIStatus) error {
	if req.ProofPackID == nil {
		return nil
	}
	pack, err := s.repo.GetPack(ctx, *req.ProofPackID)
	if err != nil {
		return nil
	}
	pr := int64(number) // Source `as i64`, including the source wrapping semantics.
	_ = s.repo.SetRepoLink(ctx, pack.ID, &repo.ID, &pr)
	_ = s.RecordCIArtifact(ctx, pack, CISummary{State: ci.State, Total: ci.Total, Passed: ci.Passed, Failed: ci.Failed, URL: ci.URL})
	git := gitservice.New(repo.Path, gitservice.Options{})
	defer git.Close()
	_, _ = s.RunPRCheck(ctx, pack, req.Title, req.Description, &req.TargetBranch, git, "otto")
	return nil
}
