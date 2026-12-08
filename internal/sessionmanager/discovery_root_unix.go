//go:build unix

package sessionmanager

import "context"

func (m *Manager) RecordDiscoveryChatRoot(ctx context.Context, b DiscoveryChatRootBinding) error {
	return m.recordStudioRoot(ctx, b.sharedBinding(), discoveryStudioRoot)
}
func (m *Manager) PrepareDiscoveryChatRoot(ctx context.Context, b DiscoveryChatRootBinding, cwd string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	_, _, e := m.loadStudioRoot(b.sharedBinding(), cwd, true, discoveryStudioRoot)
	return e
}
func (m *Manager) DiscoveryChatRootContext(ctx context.Context, b DiscoveryChatRootBinding, cwd string) (context.Context, func(), error) {
	return m.studioRootContext(ctx, b.sharedBinding(), cwd, discoveryStudioRoot)
}
