package main

import (
	"context"
	"errors"
	"path/filepath"

	"otto/internal/daemon"
	"otto/internal/desktop/ownedchild"
)

// Only trusted finished deployment/control metadata supplies selected. An
// absent role preserves the compatible same-ottod entry, without discovery.
func capturedSessionHolders(ctx context.Context, executable string, selected ownedchild.Artifact) (daemon.SessionHolderFactory, error) {
	if ctx == nil {
		return nil, errors.New("holder selection requires captured lifetime")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if selected == (ownedchild.Artifact{}) {
		return daemon.SessionHoldersForExecutable(executable), nil
	}
	// current switches before the old serving daemon is stopped. Resolve once
	// to the captured generation, then verify those exact bytes; retaining the
	// mutable current alias would let later sessions execute another generation.
	resolved, err := filepath.EvalSymlinks(selected.Path)
	if err != nil {
		return nil, err
	}
	actual, err := ownedchild.CaptureArtifact(ctx, resolved)
	if err != nil {
		return nil, err
	}
	if actual.SHA256 != selected.SHA256 {
		return nil, errors.New("PTY holder differs from captured finished artifact")
	}
	return daemon.SessionHoldersForExecutable(actual.Path), nil
}
