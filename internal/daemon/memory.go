package daemon

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"

	"otto/internal/memory"
	"otto/internal/state"
)

// memoryRuntime owns the one local service lent unchanged to Proof and
// Assistant. Stop every producer before Close; Store is closed by the host last.
type memoryRuntime struct {
	service   *memory.Service
	store     *state.Store
	directory string
	ctx       context.Context
	cancel    context.CancelFunc
	warmed    chan struct{}
	mu        sync.Mutex
	closed    bool
	once      sync.Once
}

func composeMemory(parent context.Context, store *state.Store, options BootOptions) (*memoryRuntime, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil {
		return nil, errors.New("Memory composition requires actual lifetime and owned state")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	dir, err := ownedStateDirectory(parent, store)
	if err != nil {
		return nil, err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return nil, err
	}
	env := options.Environment
	if env == nil {
		env = os.Environ()
	}
	env = append([]string(nil), env...)
	lookup := func(key string) (string, bool) {
		for _, entry := range env {
			k, v, ok := strings.Cut(entry, "=")
			if ok && k == key {
				return v, true
			}
		}
		return "", false
	}
	selected := memory.SelectBackendEnv(lookup)
	var service *memory.Service
	switch selected.Mode {
	case memory.BackendRemote:
		service, err = memory.NewRemote(store, selected.RemoteURL, selected.RemoteToken)
	case memory.BackendVault:
		service, err = memory.NewWithVault(store, selected.VaultPath)
	case memory.BackendLocal:
		service, err = memory.New(store)
	default:
		return nil, errors.New("unknown Memory backend selection")
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	r := &memoryRuntime{service: service, store: store, directory: dir, ctx: ctx, cancel: cancel, warmed: make(chan struct{})}
	// Source boot warms/reconciles off the request path. The owner joins this
	// actual DDL/read/write work before the borrowed Store can be closed.
	go func() { defer close(r.warmed); r.service.WarmFTS(ctx) }()
	return r, nil
}
func (r *memoryRuntime) Close() error {
	if r == nil {
		return nil
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		r.mu.Unlock()
		<-r.warmed
		r.service.Close()
	})
	return nil
}
func (r *memoryRuntime) available(store *state.Store) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.closed && r.ctx.Err() == nil && r.store == store && r.service != nil
}
