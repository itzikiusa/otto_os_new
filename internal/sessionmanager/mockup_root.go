package sessionmanager

// MockupRootBinding is captured by the Product host after selecting an actual
// attachment. It is never decoded from request JSON, session metadata or paths.
// The source scratch path uses this attachment ID, not a user-selected WorkID.
type MockupRootBinding struct{ WorkspaceID, StoryID, AttachmentID string }

func (b MockupRootBinding) sharedBinding() RefinementRootBinding {
	return RefinementRootBinding{WorkspaceID: b.WorkspaceID, StoryID: b.StoryID, ThreadID: b.AttachmentID, WorkID: b.AttachmentID}
}
func (m *Manager) MockupDataDirMatches(dir string) bool { return m.RefinementDataDirMatches(dir) }
