package vaultdocs

import (
	"context"
	"otto/internal/vault"
)

// Authority is minted from the shared Vault service and revalidated by the
// actual manager; caller metadata cannot grant protected-directory access.
func (s *Service) vaultTurnContext(ctx context.Context, workspace string, v vault.VaultRec) (context.Context, func(), error) {
	return s.manager.VaultRootContext(ctx, s.vault, workspace, v.ID, v.RootPath)
}
