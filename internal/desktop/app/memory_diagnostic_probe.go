//go:build otto_go_memdiag

package app

import (
	"context"
	"otto/internal/gomemdiag"
	"path/filepath"
)

func startGoMemoryDiagnostic(ctx context.Context, stateDir string) (func() error, error) {
	// Native callers retain the same captured <profile>/desktop state root.
	// StartIfEnabled is inert without a private, profile-bound marker.
	owner, err := gomemdiag.StartIfEnabled(ctx, "desktop", filepath.Dir(stateDir), nil)
	if err != nil {
		return nil, err
	}
	return owner.Close, nil
}
