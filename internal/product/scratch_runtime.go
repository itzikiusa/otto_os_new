package product

import (
	"context"
	"log/slog"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"sync"
	"time"
)

type scratchSweepState struct {
	mu       sync.Mutex
	last     uint64
	sweeping bool
}

var productScratchSweep scratchSweepState

// ScheduleScratchSweep uses the source process-wide hour/one-in-flight gate.
// The accepted job belongs to this same Runtime; Close joins even the blocking
// filesystem sweep before the host can release its selected Store.
func (r *Runtime) ScheduleScratchSweep() {
	now := time.Now().Unix()
	stamp := uint64(0)
	if now >= 0 {
		stamp = uint64(now)
	}
	_, _ = r.startScratchSweep(&productScratchSweep, stamp)
}
func (r *Runtime) startScratchSweep(state *scratchSweepState, now uint64) (<-chan studioResult[struct{}], bool) {
	state.mu.Lock()
	if state.sweeping || (state.last != 0 && (now < state.last || now-state.last < uint64(scratchSweepEvery/time.Second))) {
		state.mu.Unlock()
		return nil, false
	}
	state.sweeping = true
	state.last = now
	state.mu.Unlock()
	release := func() { state.mu.Lock(); state.sweeping = false; state.mu.Unlock() }
	done, e := startStudio(r.tasks, func(ctx context.Context) (struct{}, error) {
		defer release()
		root := filepath.Join(r.options.TempDir, ScratchRoot)
		keep, e := sessionsrepo.New(r.options.Host.options.Store).UnarchivedCWDsUnder(ctx, root)
		if e != nil {
			slog.Warn("product scratch sweep skipped")
			return struct{}{}, nil
		}
		SweepStaleScratch(root, ScratchMaxAge, keep)
		return struct{}{}, nil
	})
	if e != nil {
		release()
		return nil, false
	}
	return done, true
}
