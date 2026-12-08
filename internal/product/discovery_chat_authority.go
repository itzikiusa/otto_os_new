package product

import (
	"context"
	"path/filepath"
	"strings"

	"otto/internal/productrepo"
	"otto/internal/sessionmanager"
)

func discoveryRootBinding(chat productrepo.DiscoveryChat) sessionmanager.DiscoveryChatRootBinding {
	return sessionmanager.DiscoveryChatRootBinding{WorkspaceID: chat.WorkspaceID, StoryID: chat.StoryID, ChatID: chat.ID, WorkID: filepath.Base(chat.CWD)}
}

// Only CreateChat's generated fallback calls this mint. A user-linked CWD,
// including one copied from another chat, never establishes provenance. The
// lossy source display conversion is not a filesystem authority: the exact raw
// selected-root spelling must match before any receipt is written.
func (d *DiscoveryChat) recordDiscoveryRoot(ctx context.Context, chat productrepo.DiscoveryChat) error {
	manager := d.options.Runtime.options.Host.options.Manager
	if !manager.DiscoveryChatDataDirMatches(d.options.DataDir) || chat.CWD != joinCapturedProductPath(d.options.DataDir, "product/discovery-chat/"+filepath.Base(chat.CWD)) {
		return nil
	}
	return manager.RecordDiscoveryChatRoot(ctx, discoveryRootBinding(chat))
}
func (d *DiscoveryChat) usesOwnedDiscoveryRoot(chat productrepo.DiscoveryChat) bool {
	return d.options.Runtime.options.Host.options.Manager.DiscoveryChatDataDirMatches(d.options.DataDir) && strings.HasPrefix(chat.CWD, joinCapturedProductPath(d.options.DataDir, "product/discovery-chat/"))
}
func (d *DiscoveryChat) prepareDiscoveryRoot(ctx context.Context, chat productrepo.DiscoveryChat) (bool, error) {
	if !d.usesOwnedDiscoveryRoot(chat) {
		return false, nil
	}
	return true, d.options.Runtime.options.Host.options.Manager.PrepareDiscoveryChatRoot(ctx, discoveryRootBinding(chat), chat.CWD)
}
func (d *DiscoveryChat) discoveryTurnContext(ctx context.Context, chat productrepo.DiscoveryChat) (context.Context, func(), error) {
	if !d.usesOwnedDiscoveryRoot(chat) {
		return ctx, func() {}, nil
	}
	return d.options.Runtime.options.Host.options.Manager.DiscoveryChatRootContext(ctx, discoveryRootBinding(chat), chat.CWD)
}
