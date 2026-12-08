package gitservice

import (
	"context"
	"strings"
)

// GitPlanInput carries strictly non-secret, non-credential plan metadata for
// normalization (never raw tokens, private keys, or repository exec handles).
type GitPlanInput struct {
	BranchName string `json:"branch_name"`
	BaseRef    string `json:"base_ref,omitempty"`
	TagName    string `json:"tag_name,omitempty"`
}

// GitPlanNormalized is the pure normalized output returned by either an
// optional installed Git worker or the built-in daemon normalizer.
type GitPlanNormalized struct {
	BranchName   string `json:"branch_name"`
	BaseRef      string `json:"base_ref,omitempty"`
	TagName      string `json:"tag_name,omitempty"`
	WorktreeSlug string `json:"worktree_slug,omitempty"`
	NormalizedBy string `json:"normalized_by"`
}

// GitPlanNormalizer is an optional worker seam for pure Git plan/label
// normalization. Returning (zero, false, nil) declines cleanly so the daemon
// falls back to BuiltinGitPlanNormalizer while keeping all git execution,
// credentials, and repository ownership strictly inside the daemon.
type GitPlanNormalizer interface {
	NormalizePlan(ctx context.Context, in GitPlanInput) (GitPlanNormalized, bool, error)
}

func sanitizeWorktreeSlug(branch string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(branch) {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
		if ok {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "worktree"
	}
	return out
}

func BuiltinNormalizeGitPlan(in GitPlanInput) GitPlanNormalized {
	branch := strings.TrimSpace(in.BranchName)
	base := strings.TrimSpace(in.BaseRef)
	tag := strings.TrimSpace(in.TagName)
	return GitPlanNormalized{
		BranchName:   branch,
		BaseRef:      base,
		TagName:      tag,
		WorktreeSlug: sanitizeWorktreeSlug(branch),
		NormalizedBy: "daemon",
	}
}

// NormalizeGitPlanWithOptionalSeam delegates pure plan normalization to seam
// when present and falls back transparently to BuiltinNormalizeGitPlan on nil,
// clean decline, or seam error.
func NormalizeGitPlanWithOptionalSeam(ctx context.Context, seam GitPlanNormalizer, in GitPlanInput) GitPlanNormalized {
	if seam != nil {
		if out, handled, err := seam.NormalizePlan(ctx, in); err == nil && handled && strings.TrimSpace(out.BranchName) != "" {
			if out.NormalizedBy == "" {
				out.NormalizedBy = "worker"
			}
			return out
		}
	}
	return BuiltinNormalizeGitPlan(in)
}
