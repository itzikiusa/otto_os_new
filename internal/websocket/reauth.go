package websocket

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"otto/internal/core"
)

const (
	TerminalReauthInterval         = 5 * time.Second
	TerminalResourceReauthInterval = time.Second
)

var ErrReauthClosed = errors.New("terminal authorization watch closed")

type reauthKey struct {
	session, token string
	period         time.Duration
}
type reauthEntry struct {
	key         reauthKey
	access      TerminalAccess
	ctx         context.Context
	cancel      context.CancelFunc
	current     bool
	revision    uint64
	changed     chan struct{}
	closed      bool
	subscribers int
}

// ReauthRegistry shares one off-socket polling pass per source key. Tokens are
// private map keys and never appear in errors or diagnostics. Closing a watch
// evicts that viewer; this component has no API capable of terminating a PTY.
type ReauthRegistry struct {
	mu      sync.Mutex
	entries map[reauthKey]*reauthEntry
	closed  bool
	workers sync.WaitGroup
}

func NewReauthRegistry() *ReauthRegistry {
	return &ReauthRegistry{entries: map[reauthKey]*reauthEntry{}}
}

var processReauth = NewReauthRegistry()

func ProcessReauthRegistry() *ReauthRegistry { return processReauth }

type ReauthSubscription struct {
	registry *ReauthRegistry
	entry    *reauthEntry
	seen     uint64
	closed   bool
	done     chan struct{}
}

func (r *ReauthRegistry) Subscribe(access TerminalAccess, period time.Duration) (*ReauthSubscription, error) {
	if access.policy == nil || access.token == "" || access.Session.ID == "" || period <= 0 {
		return nil, fmt.Errorf("reauth subscription requires resolved access, session and positive cadence")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrReauthClosed
	}
	key := reauthKey{access.Session.ID, access.token, period}
	entry := r.entries[key]
	if entry == nil {
		ctx, cancel := context.WithCancel(context.Background())
		entry = &reauthEntry{key: key, access: access, ctx: ctx, cancel: cancel, current: true, changed: make(chan struct{})}
		r.entries[key] = entry
		r.workers.Add(1)
		go r.run(entry)
	}
	entry.subscribers++
	return &ReauthSubscription{registry: r, entry: entry, seen: entry.revision, done: make(chan struct{})}, nil
}
func (s *ReauthSubscription) Current() bool {
	s.registry.mu.Lock()
	defer s.registry.mu.Unlock()
	return s.entry.current
}

// Changed reports only modified raw verdicts. The socket applies permanent
// &= narrowing to its own capability; a later true verdict never restores it.
func (s *ReauthSubscription) Changed(ctx context.Context) (bool, error) {
	r := s.registry
	for {
		r.mu.Lock()
		entry := s.entry
		if s.closed {
			r.mu.Unlock()
			return false, ErrReauthClosed
		}
		if s.seen != entry.revision {
			s.seen = entry.revision
			value := entry.current
			r.mu.Unlock()
			return value, nil
		}
		if entry.closed {
			r.mu.Unlock()
			return false, ErrReauthClosed
		}
		changed := entry.changed
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-s.done:
			return false, ErrReauthClosed
		case <-changed:
		}
	}
}
func (s *ReauthSubscription) Close() {
	r := s.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.done)
	entry := s.entry
	entry.subscribers--
	if entry.subscribers == 0 {
		r.removeLocked(entry)
	}
}
func (r *ReauthRegistry) removeLocked(entry *reauthEntry) {
	// Pointer identity is the source generation guard: an old pass finishing
	// after detach must never remove a newer pass for the same token/session.
	if r.entries[entry.key] == entry {
		delete(r.entries, entry.key)
	}
	if !entry.closed {
		entry.closed = true
		entry.cancel()
		close(entry.changed)
	}
}
func (r *ReauthRegistry) Close() {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		for _, entry := range r.entries {
			r.removeLocked(entry)
		}
	}
	r.mu.Unlock()
	r.workers.Wait()
}
func (r *ReauthRegistry) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.entries) }
func (r *ReauthRegistry) run(entry *reauthEntry) {
	defer r.workers.Done()
	defer func() { r.mu.Lock(); r.removeLocked(entry); r.mu.Unlock() }()
	tick := time.NewTicker(entry.key.period)
	defer tick.Stop()
	for {
		select {
		case <-entry.ctx.Done():
			return
		case <-tick.C:
		}
		current, e := entry.access.policy.config.Sessions.Get(entry.ctx, entry.key.session)
		if entry.ctx.Err() != nil {
			return
		}
		if e != nil {
			kind, _ := errorKind(e)
			if kind == core.Internal {
				continue
			}
			return
		}
		allowed, e := entry.access.Check(entry.ctx, current)
		if entry.ctx.Err() != nil {
			return
		}
		if e != nil {
			kind, _ := errorKind(e)
			if kind == core.Internal {
				continue
			}
			return
		}
		r.mu.Lock()
		if entry.closed || r.entries[entry.key] != entry {
			r.mu.Unlock()
			return
		}
		if entry.current != allowed {
			entry.current = allowed
			entry.revision++
			close(entry.changed)
			entry.changed = make(chan struct{})
		}
		r.mu.Unlock()
	}
}
