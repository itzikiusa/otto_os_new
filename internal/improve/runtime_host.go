package improve

import (
	"context"
	"otto/internal/events"
	"otto/internal/state"
)

// CreateRun exposes the actual source transactional workspace admission for
// trusted hosts that durably associate/checkpoint a run before executing it.
func (e *Engine) CreateRun(ctx context.Context, workspace string, trigger Trigger) (Run, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	defer done()
	row, err := e.repo.createRunForTrigger(ctx, workspace, trigger)
	return publicRun(row), err
}

// UsesStore/UsesEvents report dependency identity, not runtime/DB liveness.
func (e *Engine) UsesStore(store *state.Store) bool {
	return e != nil && e.FeedbackService != nil && store != nil && store.Reader != nil && store.Writer != nil && e.o.Store == store
}
func (e *Engine) UsesEvents(bus *events.Bus) bool {
	return e != nil && e.FeedbackService != nil && bus != nil && e.o.Events == bus
}
