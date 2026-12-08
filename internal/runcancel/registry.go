// Package runcancel owns source-style per-run polling flags. A fresh retry
// replaces its predecessor; releasing an old guard never unregisters a retry.
package runcancel

import (
	"strings"
	"sync"
	"sync/atomic"
)

type Registry struct {
	mu    sync.Mutex
	flags map[string]*atomic.Bool
}

func New() *Registry { return &Registry{flags: make(map[string]*atomic.Bool)} }

// WithFlags provides the source's scoped lock_map operation. The callback must
// not retain/mutate the map after return or call another method on this Registry.
// Deferred unlocking keeps a panicking callback from poisoning later operations.
func (r *Registry) WithFlags(fn func(map[string]*atomic.Bool)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.flags == nil {
		r.flags = make(map[string]*atomic.Bool)
	}
	fn(r.flags)
}
func (r *Registry) Register(id string) *Guard {
	var flag *atomic.Bool
	r.WithFlags(func(m map[string]*atomic.Bool) { flag = &atomic.Bool{}; m[id] = flag })
	return &Guard{reg: r, id: id, flag: flag}
}
func (r *Registry) Join(id string) *Guard {
	var flag *atomic.Bool
	r.WithFlags(func(m map[string]*atomic.Bool) {
		flag = m[id]
		if flag == nil {
			flag = &atomic.Bool{}
			m[id] = flag
		}
	})
	return &Guard{reg: r, id: id, flag: flag}
}
func (r *Registry) Claim(id string) (*Guard, bool) {
	var flag *atomic.Bool
	r.WithFlags(func(m map[string]*atomic.Bool) {
		if _, exists := m[id]; !exists {
			flag = &atomic.Bool{}
			m[id] = flag
		}
	})
	if flag == nil {
		return nil, false
	}
	return &Guard{reg: r, id: id, flag: flag}, true
}
func (r *Registry) Flag(id string) *atomic.Bool { r.mu.Lock(); defer r.mu.Unlock(); return r.flags[id] }
func (r *Registry) Signal(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	flag := r.flags[id]
	if flag == nil {
		return false
	}
	flag.Store(true)
	return true
}
func (r *Registry) SignalPrefix(prefix string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for key, flag := range r.flags {
		if strings.HasPrefix(key, prefix) {
			flag.Store(true)
			n++
		}
	}
	return n
}
func (r *Registry) IsLive(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.flags[id]
	return ok
}
func (r *Registry) IsLivePrefix(prefix string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key := range r.flags {
		if strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}
func (r *Registry) IsSignalled(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	flag := r.flags[id]
	return flag != nil && flag.Load()
}

type Guard struct {
	reg      *Registry
	id       string
	flag     *atomic.Bool
	released atomic.Bool
}

func (g *Guard) ID() string         { return g.id }
func (g *Guard) Flag() *atomic.Bool { return g.flag }
func (g *Guard) IsCancelled() bool  { return g.flag.Load() }

// Release unregisters only this generation and reports whether it was current.
// Joining guards share the flag, so either join's release removes that same flag,
// exactly as source CancelGuard; this is not a reference-counted registration.
func (g *Guard) Release() bool {
	if g == nil || !g.released.CompareAndSwap(false, true) {
		return false
	}
	g.reg.mu.Lock()
	defer g.reg.mu.Unlock()
	if g.reg.flags[g.id] != g.flag {
		return false
	}
	delete(g.reg.flags, g.id)
	return true
}
func (g *Guard) Close() { g.Release() }
