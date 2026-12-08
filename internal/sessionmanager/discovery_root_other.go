//go:build !unix

package sessionmanager

import (
	"context"
	"errors"
)

func (m *Manager) RecordDiscoveryChatRoot(context.Context, DiscoveryChatRootBinding) error {
	return errors.New("discovery chat authority requires Unix filesystem identity")
}
func (m *Manager) PrepareDiscoveryChatRoot(context.Context, DiscoveryChatRootBinding, string) error {
	return errors.New("discovery chat authority requires Unix filesystem identity")
}
func (m *Manager) DiscoveryChatRootContext(context.Context, DiscoveryChatRootBinding, string) (context.Context, func(), error) {
	return nil, nil, errors.New("discovery chat authority requires Unix filesystem identity")
}
