package dbviewer

import (
	"sync"
	"time"

	"otto/internal/secrets"
)

const completionSecretTTL = 30 * time.Second

type completionSecret struct {
	value *string
	at    time.Time
}
type secretReader struct {
	store   secrets.SecretStore
	mu      sync.Mutex
	entries map[string]completionSecret
	now     func() time.Time
}

func newSecretReader(store secrets.SecretStore, now func() time.Time) *secretReader {
	if now == nil {
		now = time.Now
	}
	return &secretReader{store: store, entries: map[string]completionSecret{}, now: now}
}
func copySecret(value *string) *string {
	if value == nil {
		return nil
	}
	v := *value
	return &v
}
func (r *secretReader) sweepLocked(now time.Time) {
	for key, entry := range r.entries {
		if now.Sub(entry.at) >= completionSecretTTL {
			delete(r.entries, key)
		}
	}
}
func (r *secretReader) get(key string, completion bool) (*string, error) {
	if completion {
		r.mu.Lock()
		r.sweepLocked(r.now())
		entry, ok := r.entries[key]
		r.mu.Unlock()
		if ok {
			return copySecret(entry.value), nil
		}
	}
	// A native Keychain read can block its goroutine, but never holds cache or
	// service synchronization. Only completion misses populate this cache; fresh
	// query/config operations always consult the actual store.
	value, found, e := r.store.Get(key)
	if e != nil {
		return nil, e
	}
	var optional *string
	if found {
		optional = &value
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.sweepLocked(now)
	if _, present := r.entries[key]; completion || present {
		r.entries[key] = completionSecret{value: copySecret(optional), at: now}
	}
	return optional, nil
}
func (r *secretReader) forget(key string) { r.mu.Lock(); defer r.mu.Unlock(); delete(r.entries, key) }
