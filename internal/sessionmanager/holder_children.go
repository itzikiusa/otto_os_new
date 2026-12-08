package sessionmanager

import (
	"context"
	"fmt"
	"log/slog"

	"otto/internal/pty"
)

// Keep the original Handle capability until its native holder wait completes,
// even after a session slot is cleared by kill/archive/resume or spawn rollback.
func (m *Manager) trackHolderChild(handle *pty.Handle) {
	if handle.HolderChildDone() == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneHolderChildrenLocked()
	if m.holderChildren == nil {
		m.holderChildren = make(map[*pty.Handle]struct{})
	}
	m.holderChildren[handle] = struct{}{}
}

func (m *Manager) pruneHolderChildrenLocked() {
	for handle := range m.holderChildren {
		select {
		case <-handle.HolderChildDone():
			delete(m.holderChildren, handle)
		default:
		}
	}
}

func (m *Manager) joinHolderChildren(ctx context.Context, retired []*pty.Handle) error {
	m.mu.Lock()
	m.pruneHolderChildrenLocked()
	selected := make(map[*pty.Handle]struct{}, len(m.holderChildren)+len(retired))
	for handle := range m.holderChildren {
		selected[handle] = struct{}{}
	}
	for _, handle := range retired {
		selected[handle] = struct{}{}
	}
	m.mu.Unlock()
	joining := make([]*pty.Handle, 0, len(selected))
	for handle := range selected {
		if handle.ReleaseHolderForShutdown() {
			joining = append(joining, handle)
		}
	}
	// No lifecycle lock is held here. All kills/releases were initiated before
	// any wait, so independent KillGrace intervals overlap rather than multiply.
	for _, handle := range joining {
		owned, err := handle.WaitHolderShutdown(ctx)
		if err != nil {
			return fmt.Errorf("join PTY holder shutdown (original_child=%t): %w", owned, err)
		}
		if !owned {
			slog.Debug("shutdown: adopted holder socket retired; native child wait unavailable")
		}
	}
	m.mu.Lock()
	m.pruneHolderChildrenLocked()
	m.mu.Unlock()
	return nil
}
