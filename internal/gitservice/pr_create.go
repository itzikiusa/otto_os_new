package gitservice

import (
	"context"
	"otto/internal/auth"
	"otto/internal/core"
)

// PRProofHost is the actual host's proof gate and post-create association hook.
// Callers borrow it for this operation; this helper owns no background lifetime.
type PRProofHost interface {
	CheckPRAllowed(context.Context, string, CreatePrRequest) error
	AfterPRCreated(context.Context, Repo, uint64, CreatePrRequest, CIStatus) error
}

// CreatePRForRepo is the source in-process create path shared by HTTP and
// workflows: proof, provider credential ownership, actual forge creation, CI,
// then the best-effort proof association. Request policy stays with the caller.
func CreatePRForRepo(ctx context.Context, a auth.Context, repo Repo, request CreatePrRequest, options ProviderContextOptions, proof PRProofHost) (PrSummary, error) {
	if proof != nil {
		if e := proof.CheckPRAllowed(ctx, repo.WorkspaceID, request); e != nil {
			return PrSummary{}, e
		}
	} else if request.ProofPackID != nil {
		return PrSummary{}, core.Error{Kind: core.Upstream, Detail: "proof service is unavailable for a linked PR request"}
	}
	provider, remote, _, e := ResolveProviderContext(ctx, a, repo, options)
	if e != nil {
		return PrSummary{}, e
	}
	created, e := provider.CreatePR(ctx, remote, request)
	if e != nil {
		return PrSummary{}, e
	}
	ci := provider.CIStatus(ctx, remote, created.Number)
	if proof != nil {
		_ = proof.AfterPRCreated(ctx, repo, created.Number, request, ci)
	}
	return created, nil
}
