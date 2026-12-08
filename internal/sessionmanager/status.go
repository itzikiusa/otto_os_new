package sessionmanager

import (
	"context"
	"time"

	"otto/internal/events"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
)

const statusTickInterval = 2 * time.Second
const workingWindow = 5 * time.Second
const unviewedHistoryAfter = 10 * time.Minute

type statusWatch struct {
	current        sessionmodel.Status
	adoptedQuietAt *time.Time
	unviewedSince  *time.Time
	outputRevision uint64
	inputEpoch     uint64
	worked         bool
	pending        *turnAttention
}

func newStatusWatch(handle *pty.Handle, readopted bool) *statusWatch {
	watch := &statusWatch{current: sessionmodel.Running}
	if readopted {
		at := handle.LastOutputAt()
		watch.adoptedQuietAt = &at
		watch.outputRevision = handle.OutputRevision()
	}
	return watch
}
func (m *Manager) statusTick(ctx context.Context, row sessionmodel.Session, handle *pty.Handle, slot *sessionState, watch *statusWatch, now time.Time) {
	if ctx.Err() != nil || m.shuttingDown.Load() {
		return
	}
	m.mu.Lock()
	owned := m.sessions[row.ID] == slot && !slot.removed && slot.handle == handle
	attached := len(slot.conns) > 0
	m.mu.Unlock()
	if !owned {
		watch.pending = nil
		return
	}
	if attached {
		watch.unviewedSince = nil
	} else {
		if watch.unviewedSince == nil {
			start := now
			watch.unviewedSince = &start
		}
		if now.Sub(*watch.unviewedSince) >= unviewedHistoryAfter {
			handle.SetHistoryCap(pty.UnviewedScrollbackLines)
		}
	}
	if !slot.lifecycle.TryLock() {
		return
	}
	m.mu.Lock()
	owned = m.sessions[row.ID] == slot && !slot.removed && slot.handle == handle
	inputEpoch := slot.inputEpoch
	m.mu.Unlock()
	if !owned || ctx.Err() != nil || handle.HasExited() {
		slot.lifecycle.Unlock()
		return
	}
	revision, outputAt := handle.OutputRevision(), handle.LastOutputAt()
	next := sessionmodel.Idle
	if now.Sub(outputAt) < workingWindow {
		next = sessionmodel.Working
	}
	if inputEpoch != watch.inputEpoch {
		watch.pending, watch.worked = nil, false
		watch.inputEpoch = inputEpoch
	}
	if revision != watch.outputRevision {
		watch.pending = nil
		watch.outputRevision = revision
		if next == sessionmodel.Working {
			watch.worked = true
		}
	}
	previous := watch.current
	if next != previous {
		var err error
		var admitted bool
		quiet := watch.adoptedQuietAt != nil && outputAt.Equal(*watch.adoptedQuietAt)
		if quiet {
			admitted, err = m.repo.TryUpdateObservedStatus(ctx, row.ID, next, true)
		} else {
			watch.adoptedQuietAt = nil
			admitted, err = m.repo.TryUpdateObservedStatus(ctx, row.ID, next, false)
		}
		if err != nil || !admitted {
			slot.lifecycle.Unlock()
			return
		}
		watch.current = next
		m.publish(events.SessionStatus{SessionID: row.ID, WorkspaceID: row.WorkspaceID, Status: next})
		if previous == sessionmodel.Working && next == sessionmodel.Idle && watch.worked && revision > 0 && turnAttentionWanted(row) {
			watch.pending = &turnAttention{handle: handle, spawn: handle.SpawnSeq(), output: revision, outputAt: outputAt, input: inputEpoch, idleAt: now, confirm: m.idleSetting(ctx, "idle_notice_confirm_secs", 45)}
		}
	}
	slot.lifecycle.Unlock()
	// Confirmation matures even while status stays Idle. The existing observer
	// owns the cancellable probe; there is no detached per-transition timer.
	if next == sessionmodel.Idle {
		m.confirmTurnAttention(ctx, row.ID, slot, watch, now)
	}
}
func (m *Manager) statusTicks(ctx context.Context, row sessionmodel.Session, handle *pty.Handle, slot *sessionState, readopted bool) {
	watch := newStatusWatch(handle, readopted)
	ticks := m.options.statusTickSource
	if ticks == nil {
		ticker := time.NewTicker(statusTickInterval)
		defer ticker.Stop()
		ticks = ticker.C
	}
	// Tokio interval's first tick is immediate; test ticks share this real loop.
	m.statusTick(ctx, row, handle, slot, watch, time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now, ok := <-ticks:
			if !ok {
				return
			}
			m.statusTick(ctx, row, handle, slot, watch, now)
		}
	}
}
