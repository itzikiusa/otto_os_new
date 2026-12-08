package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/state"
)

// The offline swap precedes pool opening/migrations. Only a successful open is
// confirmation; an interrupted or failed migration leaves rollback authority.
func openDaemonStateWithCompaction(ctx context.Context, path string, logger *slog.Logger) (*state.Store, error) {
	return openDaemonStateWithCompactionUsing(ctx, path, logger, state.Open)
}
func openDaemonStateWithCompactionUsing(ctx context.Context, path string, logger *slog.Logger, open func(context.Context, string) (*state.Store, error)) (*state.Store, error) {
	if e := state.CheckCompactionProfile(path); e != nil {
		return nil, e
	}
	outcome := state.OfflineCompactAtBoot(ctx, path)
	if logger == nil {
		logger = slog.Default()
	}
	switch outcome.Kind {
	case state.OfflineSkipped:
		logger.Warn("offline database compaction skipped", "reason", outcome.Reason)
	case state.OfflineRolledBack:
		logger.Warn("unconfirmed offline database compaction rolled back")
	case state.OfflineCompacted:
		logger.Info("offline database compaction completed", "report", outcome.Report)
	}
	// A skipped or incomplete rollback must never open a writable pool. A
	// completed fresh swap alone may retain a marker until open/migrate succeeds.
	pending, e := state.OfflineCompactionPending(path)
	if e != nil {
		return nil, e
	}
	if pending && outcome.Kind != state.OfflineCompacted {
		return nil, fmt.Errorf("offline database compaction remains unconfirmed: %s", outcome.Reason)
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	store, e := open(ctx, path)
	if e != nil {
		return nil, e
	}
	if _, e = state.ConfirmOfflineCompactionChecked(path); e != nil {
		return nil, errors.Join(e, store.Close())
	}
	return store, nil
}
