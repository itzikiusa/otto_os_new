package sessionmanager

import "context"

// RetireProcessesForOwnerExit fences process admission and joins this manager's
// owned PTYs without closing services still borrowed by unjoined domains. The
// eventual permanent shutdown retains ownership of observers, scanners, activity
// tasks and the shared network runtime. Only disposable final owners use this.
func (m *Manager) RetireProcessesForOwnerExit(ctx context.Context) (int, error) {
	m.shutdownMu.Lock()
	defer m.shutdownMu.Unlock()
	m.permanentShutdown.Store(true)
	m.shuttingDown.Store(true)
	return m.shutdown(context.WithoutCancel(ctx))
}
