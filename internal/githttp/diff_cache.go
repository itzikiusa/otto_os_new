package githttp

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/gitservice"
	"sync"
	"time"
)

type bodySlot struct {
	body []byte
	used uint64
	last time.Time
	size int
}
type bodyFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	body    []byte
	err     error
}
type diffMemo struct {
	mu                             sync.Mutex
	slots                          map[string]bodySlot
	flights                        map[string]*bodyFlight
	total                          int
	tick                           uint64
	maxBytes, maxEntry, maxEntries int
}

func newDiffMemo() *diffMemo {
	return &diffMemo{slots: map[string]bodySlot{}, flights: map[string]*bodyFlight{}, maxBytes: 64 << 20, maxEntry: 16 << 20, maxEntries: 512}
}
func (m *diffMemo) remove(key string) {
	if slot, ok := m.slots[key]; ok {
		m.total -= slot.size
		delete(m.slots, key)
	}
}
func (m *diffMemo) put(key string, body []byte) {
	size := len(key) + len(body)
	if size > m.maxEntry || size > m.maxBytes {
		return
	}
	m.remove(key)
	for len(m.slots) > 0 && (m.total+size > m.maxBytes || len(m.slots) >= m.maxEntries) {
		var oldest string
		tick := ^uint64(0)
		for key, slot := range m.slots {
			if slot.used < tick {
				oldest, tick = key, slot.used
			}
		}
		m.remove(oldest)
	}
	m.tick++
	m.slots[key] = bodySlot{body, m.tick, time.Now(), size}
	m.total += size
}
func (m *diffMemo) sweep(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, slot := range m.slots {
		if now.Sub(slot.last) > 10*time.Minute {
			m.remove(key)
		}
	}
	if len(m.slots) == 0 {
		m.slots = map[string]bodySlot{}
	}
}
func (h *Handler) diffBody(ctx context.Context, key string, compute func(context.Context) ([]byte, error)) ([]byte, string, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, "miss", core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	m := h.diffs
	m.mu.Lock()
	if slot, ok := m.slots[key]; ok {
		m.tick++
		slot.used = m.tick
		slot.last = time.Now()
		m.slots[key] = slot
		m.mu.Unlock()
		h.mu.Unlock()
		return slot.body, "hit", nil
	}
	flight := m.flights[key]
	if flight == nil {
		shared, cancel := context.WithCancel(h.lifecycle)
		flight = &bodyFlight{done: make(chan struct{}), cancel: cancel}
		m.flights[key] = flight
		h.tasks.Add(1)
		go func(flight *bodyFlight) {
			defer h.tasks.Done()
			body, err := compute(shared)
			m.mu.Lock()
			flight.body, flight.err = body, err
			if m.flights[key] == flight {
				delete(m.flights, key)
				if err == nil && shared.Err() == nil {
					m.put(key, body)
				}
			}
			close(flight.done)
			m.mu.Unlock()
			cancel()
		}(flight)
	}
	flight.waiters++
	m.mu.Unlock()
	h.mu.Unlock()
	select {
	case <-ctx.Done():
		m.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			flight.cancel()
			if m.flights[key] == flight {
				delete(m.flights, key)
			}
		}
		m.mu.Unlock()
		return nil, "miss", ctx.Err()
	case <-flight.done:
		m.mu.Lock()
		flight.waiters--
		body, err := flight.body, flight.err
		m.mu.Unlock()
		return body, "miss", err
	}
}
func immutableDiffKey(ctx context.Context, git *gitservice.LocalGit, target gitservice.DiffTarget, options gitservice.DiffOptions) (gitservice.DiffTarget, string, bool) {
	switch target.Kind {
	case "commit", "range", "merge_base":
	default:
		return target, "", false
	}
	var err error
	target.A, err = git.ResolveCommit(ctx, target.A)
	if err != nil {
		return target, "", false
	}
	if target.Kind != "commit" {
		target.B, err = git.ResolveCommit(ctx, target.B)
		if err != nil {
			return target, "", false
		}
	}
	mode := "full"
	if options.Summary {
		mode = "summary"
	} else if options.Caps != nil {
		mode = fmt.Sprintf("capped:%d:%d", options.Caps.FileLines, options.Caps.TotalLines)
	}
	path, oldPath := "", ""
	if options.Path != nil {
		path = *options.Path
	}
	if options.OldPath != nil {
		oldPath = *options.OldPath
	}
	return target, fmt.Sprintf("%s\x00%s\x00%s:%s\x00%s\x00%s\x00%s", git.Path(), target.Kind, target.A, target.B, path, oldPath, mode), true
}
func (h *Handler) cachedDiff(ctx context.Context, git *gitservice.LocalGit, target gitservice.DiffTarget, options gitservice.DiffOptions) ([]byte, string, error) {
	resolved, key, cache := immutableDiffKey(ctx, git, target, options)
	if !cache {
		resolved = target
	}
	compute := func(ctx context.Context) ([]byte, error) {
		result, err := git.Diff(ctx, resolved, options)
		if err != nil {
			return nil, err
		}
		return json.Marshal(result)
	}
	if cache {
		return h.diffBody(ctx, key, compute)
	}
	body, err := compute(ctx)
	return body, "off", err
}
