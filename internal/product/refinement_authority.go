package product

import (
	"context"
	"path/filepath"
	"strings"

	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
)

// Only CreateThread's genuinely generated fallback branch calls this mint.
// Linked discovery paths, including copies of an existing refinement cwd,
// never acquire authority just because their spelling resembles that root.
func (f *Refinement) recordRefinementRoot(ctx context.Context, thread productrepo.RefinementThread) error {
	manager := f.options.Runtime.options.Host.options.Manager
	if !manager.RefinementDataDirMatches(f.options.DataDir) {
		return nil
	}
	return manager.RecordRefinementRoot(ctx, refinementRootBinding(thread))
}
func refinementRootBinding(thread productrepo.RefinementThread) sessionmanager.RefinementRootBinding {
	return sessionmanager.RefinementRootBinding{WorkspaceID: thread.WorkspaceID, StoryID: thread.StoryID, ThreadID: thread.ID, WorkID: filepath.Base(thread.CWD)}
}
func (f *Refinement) refinementTurnContext(ctx context.Context, thread productrepo.RefinementThread) (context.Context, func(), error) {
	manager := f.options.Runtime.options.Host.options.Manager
	if !manager.RefinementDataDirMatches(f.options.DataDir) || !strings.HasPrefix(thread.CWD, joinCapturedProductPath(f.options.DataDir, "product/refine/")) {
		return ctx, func() {}, nil
	}
	return manager.RefinementRootContext(ctx, refinementRootBinding(thread), thread.CWD)
}

func (f *Refinement) prepareRefinementRoot(ctx context.Context, thread productrepo.RefinementThread) (bool, error) {
	manager := f.options.Runtime.options.Host.options.Manager
	if !manager.RefinementDataDirMatches(f.options.DataDir) || !strings.HasPrefix(thread.CWD, joinCapturedProductPath(f.options.DataDir, "product/refine/")) {
		return false, nil
	}
	return true, manager.PrepareRefinementRoot(ctx, refinementRootBinding(thread), thread.CWD)
}
