package githttp

import (
	"context"
	"otto/internal/auth"
	"otto/internal/gitservice"
)

// ProviderBinding borrows the exact Git HTTP host services for in-process
// feature callers. It grants no HTTP route authority. The borrower must finish
// before Handler.Close, including its owned remote-refresh command services.
type ProviderBinding struct {
	Store        *gitservice.Store
	Context      gitservice.ProviderContextOptions
	LocalOptions gitservice.Options
	Proof        gitservice.PRProofHost
}

func (h *Handler) BorrowProviderBinding() ProviderBinding {
	local := h.o.LocalOptions
	local.Environment = append([]string(nil), local.Environment...)
	return ProviderBinding{Store: h.o.Store, LocalOptions: local, Proof: h.o.Proof, Context: gitservice.ProviderContextOptions{
		Store: h.o.Store, Secrets: h.o.Secrets, RefreshRemote: h.refreshRemote, ProviderFactory: h.o.ProviderFactory,
		CanEditWorkspace: func(ctx context.Context, a auth.Context, workspace string) error {
			return h.o.Policy.Workspace(ctx, a, workspace, auth.Editor)
		},
	}}
}
