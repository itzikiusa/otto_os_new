package supervisor

import "context"

// Context observes the immutable actual supervisor lifetime. HTTP composition
// borrows it without starting plugins or owning a second scheduler/process set.
func (m *Manager) Context() context.Context {
	if m == nil {
		return nil
	}
	return m.shutdown
}
