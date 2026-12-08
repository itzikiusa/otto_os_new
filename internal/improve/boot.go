package improve

import (
	"context"
	"otto/internal/state"
)

// FailOrphanedRuns is source open-state maintenance: call once after state
// migration/maintenance and before constructing producers or restoring sessions.
// The observer owns no engine, runner, bus or Store. The boot caller logs SQL
// failures nonfatally; this function returns the actual shared repository result.
func FailOrphanedRuns(ctx context.Context, store *state.Store) (uint64, error) {
	if ctx == nil || store == nil || store.Reader == nil || store.Writer == nil {
		return 0, invalid("improvement recovery requires actual state and context")
	}
	return (repository{store: store}).failOrphanedRuns(ctx)
}
