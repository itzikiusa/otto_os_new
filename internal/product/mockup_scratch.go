package product

import (
	"context"
	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
)

func mockupRootBinding(a productrepo.ProductAttachment) sessionmanager.MockupRootBinding {
	return sessionmanager.MockupRootBinding{WorkspaceID: a.WorkspaceID, StoryID: a.StoryID, AttachmentID: a.ID}
}

// The host-selected scratch path comes only from the claimed actual attachment.
// A different configured data root receives no private manager authority.
func (m *MockupAssist) prepareMockupScratch(ctx context.Context, a productrepo.ProductAttachment, dir string) (bool, error) {
	manager := m.options.Runtime.options.Host.options.Manager
	if !manager.MockupDataDirMatches(m.options.Media.options.DataDir) {
		return false, nil
	}
	return true, manager.PrepareMockupRoot(ctx, mockupRootBinding(a), dir)
}
func (m *MockupAssist) mockupTurnContext(ctx context.Context, a productrepo.ProductAttachment, dir string) (context.Context, func(), error) {
	manager := m.options.Runtime.options.Host.options.Manager
	if !manager.MockupDataDirMatches(m.options.Media.options.DataDir) {
		return ctx, func() {}, nil
	}
	return manager.MockupRootContext(ctx, mockupRootBinding(a), dir)
}
