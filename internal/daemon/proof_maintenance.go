package daemon

import (
	"context"
	"log/slog"
	"time"

	"otto/internal/proof"
)

// The clock seam is package-private and supplied directly by private fixtures;
// no API job or host configuration can change source maintenance intervals.
func runProofMediaMaintenance(ctx context.Context, repo *proof.Repository, wait func(context.Context, time.Duration) bool) {
	if repo.MediaDir() == "" || !wait(ctx, 90*time.Second) {
		return
	}
	for {
		var cursor *string
		moved := 0
		for {
			n, next, err := repo.MigrateMediaBatch(ctx, cursor, 8)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("proof media migration batch failed", "error", err)
				break
			}
			moved += n
			if next == nil {
				break
			}
			cursor = next
			if !wait(ctx, 200*time.Millisecond) {
				return
			}
		}
		removed, err := repo.GCMediaFiles(ctx, time.Hour)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("proof media gc failed", "error", err)
			removed = 0
		}
		files, bytes := repo.MediaStoreSize()
		slog.Info("proof media store maintenance", "moved", moved, "removed", removed, "files", files, "bytes", bytes)
		if !wait(ctx, 24*time.Hour) {
			return
		}
	}
}
func waitProofMediaMaintenance(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
