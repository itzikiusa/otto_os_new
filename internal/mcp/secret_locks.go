package mcp

import (
	"context"
	"sync"
)

type secretLockEntry struct {
	permit     chan struct{}
	references int
}
type secretLockSet struct {
	mu      sync.Mutex
	entries map[string]*secretLockEntry
}
type SecretLease struct {
	set   *secretLockSet
	entry *secretLockEntry
	id    string
	once  sync.Once
}

// LockSecrets spans read/merge/store through row metadata persistence. Both
// workspace and control-plane writers must use this same Service instance.
// It grants no credential authority and holds only server IDs, never values.
func (s *Service) LockSecrets(ctx context.Context, id string) (*SecretLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	set := &s.secretLocks
	set.mu.Lock()
	if set.entries == nil {
		set.entries = map[string]*secretLockEntry{}
	}
	entry := set.entries[id]
	if entry == nil {
		entry = &secretLockEntry{permit: make(chan struct{}, 1)}
		entry.permit <- struct{}{}
		set.entries[id] = entry
	}
	entry.references++
	set.mu.Unlock()
	select {
	case <-ctx.Done():
		set.drop(id, entry)
		return nil, ctx.Err()
	case <-entry.permit:
		lease := &SecretLease{set: set, entry: entry, id: id}
		if err := ctx.Err(); err != nil {
			lease.Release()
			return nil, err
		}
		return lease, nil
	}
}
func (set *secretLockSet) drop(id string, entry *secretLockEntry) {
	set.mu.Lock()
	defer set.mu.Unlock()
	entry.references--
	if entry.references == 0 {
		delete(set.entries, id)
	}
}
func (l *SecretLease) Release() {
	if l != nil {
		l.once.Do(func() { l.entry.permit <- struct{}{}; l.set.drop(l.id, l.entry) })
	}
}
