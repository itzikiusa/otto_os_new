//go:build !unix

package sessionmanager

import (
	"context"
	"errors"
)

type RefinementRootBinding struct{ WorkspaceID, StoryID, ThreadID, WorkID string }

func (m *Manager) RefinementDataDirMatches(string) bool { return false }
func (m *Manager) RecordRefinementRoot(context.Context, RefinementRootBinding) error {
	return errors.New("refinement authority requires Unix filesystem identity")
}
func (m *Manager) RefinementRootContext(context.Context, RefinementRootBinding, string) (context.Context, func(), error) {
	return nil, nil, errors.New("refinement authority requires Unix filesystem identity")
}
func (m *Manager) refinementRoot(context.Context, string, string) string { return "" }

func (m *Manager) PrepareRefinementRoot(context.Context, RefinementRootBinding, string) error {
	return errors.New("refinement authority requires Unix filesystem identity")
}
