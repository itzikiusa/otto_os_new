package githttp

import (
	"context"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strconv"
	"sync"
	"time"
)

type prDiffSlot struct {
	value    gitservice.DiffResponse
	at, last time.Time
	used     uint64
	size     int
}
type prDiffFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	value   *gitservice.DiffResponse
	err     error
}
type prDiffMemo struct {
	mu      sync.Mutex
	slots   map[string]prDiffSlot
	flights map[string]*prDiffFlight
	total   int
	tick    uint64
}

func newPRDiffMemo() *prDiffMemo {
	return &prDiffMemo{slots: map[string]prDiffSlot{}, flights: map[string]*prDiffFlight{}}
}
func (m *prDiffMemo) remove(key string) {
	if slot, ok := m.slots[key]; ok {
		m.total -= slot.size
		delete(m.slots, key)
	}
}
func (m *prDiffMemo) get(key string) *gitservice.DiffResponse {
	slot, ok := m.slots[key]
	if !ok {
		return nil
	}
	now := time.Now()
	if now.Sub(slot.at) >= time.Minute {
		m.remove(key)
		return nil
	}
	m.tick++
	slot.used = m.tick
	slot.last = now
	m.slots[key] = slot
	return &slot.value
}
func (m *prDiffMemo) put(key string, value gitservice.DiffResponse) {
	size := gitservice.ApproxDiffBytes(value)
	if size > 64<<20 {
		return
	}
	m.remove(key)
	for len(m.slots) > 0 && (m.total+size > 96<<20 || len(m.slots) >= 32) {
		oldest := ""
		tick := ^uint64(0)
		for k, v := range m.slots {
			if v.used < tick {
				oldest = k
				tick = v.used
			}
		}
		m.remove(oldest)
	}
	m.tick++
	now := time.Now()
	m.slots[key] = prDiffSlot{value, now, now, m.tick, size}
	m.total += size
}
func (m *prDiffMemo) sweep(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, v := range m.slots {
		if now.Sub(v.last) >= 10*time.Minute {
			m.remove(key)
		}
	}
}
func (h *Handler) prDiffRead(ctx context.Context, key string, compute func(context.Context) (*gitservice.DiffResponse, error)) (*gitservice.DiffResponse, string, error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, "miss", core.Error{Kind: core.Upstream, Detail: "git service is shutting down"}
	}
	m := h.prDiffs
	m.mu.Lock()
	if value := m.get(key); value != nil {
		m.mu.Unlock()
		h.mu.Unlock()
		return value, "hit", nil
	}
	flight := m.flights[key]
	if flight == nil {
		shared, cancel := context.WithCancel(h.lifecycle)
		flight = &prDiffFlight{done: make(chan struct{}), cancel: cancel}
		m.flights[key] = flight
		h.tasks.Add(1)
		go func(f *prDiffFlight) {
			defer h.tasks.Done()
			value, err := compute(shared)
			if err == nil && value != nil {
				gitservice.CompleteDiffCounts(value)
			}
			m.mu.Lock()
			f.value, f.err = value, err
			if m.flights[key] == f {
				delete(m.flights, key)
				if err == nil && value != nil && shared.Err() == nil {
					m.put(key, *value)
				}
			}
			close(f.done)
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
		value, err := flight.value, flight.err
		m.mu.Unlock()
		return value, "miss", err
	}
}
func (h *Handler) prDiffHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	repo, _, ok := h.repo(w, r, a, p["id"], auth.Viewer)
	if !ok {
		return
	}
	number, err := strconv.ParseUint(p["number"], 10, 64)
	if err != nil {
		httpjson.Text(w, 400, "Invalid URL: Cannot parse `number`: invalid digit found in string")
		return
	}

	query, err := parseQuery(r)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	summary, err := queryBool(query, "summary", false)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	full, err := queryBool(query, "full", false)
	if err != nil {
		httpjson.Text(w, 400, err.Error())
		return
	}
	options := gitservice.DiffOptions{Path: blankOption(query.Get("path")), OldPath: blankOption(query.Get("old_path")), Summary: summary}
	if !summary {
		caps := gitservice.DefaultDiffCaps
		if full && options.Path != nil {
			caps = gitservice.FullFileDiffCaps
		}
		options.Caps = &caps
	}
	provider, remote, account, err := h.providerContext(r.Context(), a, repo)
	if err != nil {
		problem(w, r, err)
		return
	}
	key := fmt.Sprintf("%s\x00%s/%s\x00%d\x00%s\x00%s", repo.ID, remote.Owner, remote.Repo, number, account, query.Get("rev"))
	m := h.prDiffs
	m.mu.Lock()
	value := m.get(key)
	m.mu.Unlock()
	cache := "hit"
	if value == nil {
		if options.Path != nil || summary {
			narrow := key + "\x00summary"
			if options.Path != nil {
				narrow = key + "\x00file\x00" + *options.Path + "\x00" + query.Get("old_path")
			}
			value, cache, err = h.prDiffRead(r.Context(), narrow, func(ctx context.Context) (*gitservice.DiffResponse, error) {
				if options.Path != nil {
					return provider.GetPRFileDiff(ctx, remote, number, *options.Path, options.OldPath)
				}
				return provider.GetPRDiffSummary(ctx, remote, number)
			})
		}
		if err == nil && value == nil {
			value, cache, err = h.prDiffRead(r.Context(), key, func(ctx context.Context) (*gitservice.DiffResponse, error) {
				result, err := provider.GetPRDiff(ctx, remote, number)
				return &result, err
			})
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	result := gitservice.CappedDiffView(*value, options)
	w.Header().Set("x-otto-diff-cache", cache)
	writeJSON(w, r, 200, result)
}
