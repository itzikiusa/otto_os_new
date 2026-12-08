package daemon

import (
	"context"

	"otto/internal/auth"
)

// List exposes the same owner's retained snapshot for Debug panel reopen.
// The renderer checks its active project root before attaching to a live session.
func (c *localDebugController) List(wait context.Context, actor auth.Context) ([]localDebugSnapshot, error) {
	if _, err := authorizeLocalDebugActor(wait, actor); err != nil {
		return nil, err
	}
	if err := wait.Err(); err != nil {
		return nil, err
	}

	c.mu.Lock()
	active := c.active
	c.mu.Unlock()
	if active == nil || active.owner != actor.EffectiveUser.ID {
		return []localDebugSnapshot{}, nil
	}

	active.mu.Lock()
	defer active.mu.Unlock()
	return []localDebugSnapshot{active.snapshot}, nil
}
