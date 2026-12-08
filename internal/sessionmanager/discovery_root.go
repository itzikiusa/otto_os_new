package sessionmanager

// DiscoveryChatRootBinding is a trusted host-only Go seam, never decoded from a
// request, session metadata or an imported chat. Only a freshly generated
// Product fallback may mint it. WorkID is the generated per-chat nonce.
type DiscoveryChatRootBinding struct{ WorkspaceID, StoryID, ChatID, WorkID string }

// Reuse the reviewed receipt/descriptor machinery without changing legacy
// refinement receipt bytes. Its internal ThreadID slot is the conversation ID;
// private issuer-selected namespaces keep the two domains separate.
func (b DiscoveryChatRootBinding) sharedBinding() RefinementRootBinding {
	return RefinementRootBinding{WorkspaceID: b.WorkspaceID, StoryID: b.StoryID, ThreadID: b.ChatID, WorkID: b.WorkID}
}
func (m *Manager) DiscoveryChatDataDirMatches(dir string) bool {
	return m.RefinementDataDirMatches(dir)
}
