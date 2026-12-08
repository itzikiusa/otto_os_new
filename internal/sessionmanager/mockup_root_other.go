//go:build !unix

package sessionmanager

import (
	"context"
	"errors"
)

func (m *Manager) PrepareMockupRoot(context.Context, MockupRootBinding, string) error {
	return errors.New("mockup authority requires Unix filesystem identity")
}
func (m *Manager) MockupRootContext(context.Context, MockupRootBinding, string) (context.Context, func(), error) {
	return nil, nil, errors.New("mockup authority requires Unix filesystem identity")
}
