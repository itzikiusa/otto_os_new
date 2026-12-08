package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

func (b *Backend) finishSurfaceData(record *presentationRecord, operation *surfaceDataOperation, result json.RawMessage, outcome error) {
	b.presentationMu.Lock()
	defer b.presentationMu.Unlock()
	delete(b.surfaces.pendingData, operation.key)
	delete(record.evals, operation)
	// Completed records keep only the canonical request hash and owned result,
	// never the JS/URL payload or an arbitrary native error's retained object.
	if outcome != nil {
		operation.err = errors.New(strings.Clone(outcome.Error()))
		operation.cacheBytes = len(operation.err.Error())
	} else {
		operation.result = append(json.RawMessage(nil), result...)
		operation.cacheBytes = len(operation.result)
	}
	if !b.closed.Load() && !record.retired && record.epoch == operation.key.epoch && operation.cacheBytes <= SurfaceTerminalBytes {
		if b.surfaces.terminal == nil {
			b.surfaces.terminal = make(map[surfaceDataKey]*surfaceDataOperation)
		}
		for len(b.surfaces.terminal) >= SurfaceTerminalLimit || b.surfaces.bytes+operation.cacheBytes > SurfaceTerminalBytes {
			front := b.surfaces.lru.Front()
			if front == nil {
				break
			}
			old := front.Value.(*surfaceDataOperation)
			delete(b.surfaces.terminal, old.key)
			b.surfaces.bytes -= old.cacheBytes
			b.surfaces.lru.Remove(front)
			old.lru = nil
		}
		operation.lru = b.surfaces.lru.PushBack(operation)
		b.surfaces.terminal[operation.key] = operation
		b.surfaces.bytes += operation.cacheBytes
	}
	// Oversized/evicted outcomes still belong to their original waiters. They
	// are simply absent from backend replay lookup; high-water makes retries
	// Expired rather than repeating an accepted effect.
	close(operation.done)
	b.releaseSurfaceOwnerLocked(true)
}

// Close fences first, then cancels and joins original managed owners off-main.
// A canceled wait retains the platform and drain owner for a later Close retry.
// Native main-thread close must not wait on itself; callers retain the existing
// backend/Host rule to perform joined shutdown off the AppKit main thread.
func (b *Backend) drainSurfaces(ctx context.Context) error {
	b.presentationMu.Lock()
	evals := make([]*surfaceDataOperation, 0)
	for _, operation := range b.surfaces.pendingData {
		if operation.isEval {
			evals = append(evals, operation)
		}
	}
	pending := b.surfaces.pending
	drained := b.surfaces.drained
	b.presentationMu.Unlock()
	for _, operation := range evals {
		b.cancelSurfaceEval(operation)
	}
	if pending > 0 {
		select {
		case <-drained:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	b.presentationMu.Lock()
	b.surfaces.lifetimes = nil
	b.surfaces.pendingData = nil
	b.surfaces.terminal = nil
	b.surfaces.lru.Init()
	b.surfaces.bytes = 0
	b.presentationMu.Unlock()
	return nil
}
