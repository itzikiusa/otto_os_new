package shortcuts

import (
	"context"
	"encoding/json"
	"otto/internal/desktop/bridge"
	"sync"
	"sync/atomic"
)

type NativeOptions struct {
	// Event receives only a currently registered native owner/id. The provider
	// invokes it outside AppKit's callback stack and without holding owner locks.
	Event func(Event)
}
type nativePlatform interface {
	execute(context.Context, string, any) (json.RawMessage, error)
	close(context.Context) error
}
type Backend struct {
	options      NativeOptions
	platform     nativePlatform
	effect       chan struct{}
	mu           sync.RWMutex
	active       map[HotKey]uint64
	identities   map[uint64]HotKey
	closed       atomic.Bool
	nativeClosed bool
	dispatching  bool
	queued       []nativeEvent
}

type nativeEvent struct {
	identity uint64
	key      HotKey
	pressed  bool
}

var _ Native = (*Backend)(nil)

func NewNative(options NativeOptions) (*Backend, error) {
	if options.Event == nil {
		return nil, bridge.ErrUnavailable
	}
	b := &Backend{options: options, effect: make(chan struct{}, 1), active: map[HotKey]uint64{}, identities: map[uint64]HotKey{}}
	p, err := newNativePlatform(b)
	if err != nil {
		return nil, err
	}
	b.platform = p
	return b, nil
}
func (b *Backend) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.closed.Load() {
		return bridge.ErrUnavailable
	}
	return nil
}
func (b *Backend) acquire(ctx context.Context) error {
	if err := b.ready(ctx); err != nil {
		return err
	}
	select {
	case b.effect <- struct{}{}:
		if err := b.ready(ctx); err != nil {
			<-b.effect
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (b *Backend) release() { <-b.effect }

// Start installs the real Carbon handler after AppKit is initialized. Go
// construction itself allocates no event tap/handler/global registrations.
func (b *Backend) Start(ctx context.Context) error {
	if err := b.acquire(ctx); err != nil {
		return err
	}
	defer b.release()
	_, err := b.platform.execute(ctx, "start", nil)
	return err
}
func (b *Backend) Register(ctx context.Context, key HotKey) error {
	if err := b.acquire(ctx); err != nil {
		return err
	}
	defer b.release()
	raw, err := b.platform.execute(ctx, "register", key)
	if err != nil {
		return err
	}
	var id uint64
	if err = json.Unmarshal(raw, &id); err != nil {
		return err
	}
	if id == 0 {
		return bridge.ErrUnavailable
	}
	b.mu.Lock()
	if old, ok := b.active[key]; ok {
		delete(b.identities, old)
	}
	b.active[key] = id
	b.identities[id] = key
	b.mu.Unlock()
	return nil
}
func (b *Backend) Unregister(ctx context.Context, key HotKey) error {
	if err := b.acquire(ctx); err != nil {
		return err
	}
	defer b.release()
	b.mu.Lock()
	id := b.active[key]
	delete(b.active, key)
	delete(b.identities, id)
	b.mu.Unlock()
	_, err := b.platform.execute(ctx, "unregister", key)
	return err
}

// Native callbacks arrive in source order on AppKit. One draining goroutine
// preserves press/release order outside that stack, including held callbacks.
func (b *Backend) deliver(id uint64, pressed bool) {
	b.mu.Lock()
	key, ok := b.identities[id]
	if !ok || b.closed.Load() {
		b.mu.Unlock()
		return
	}
	b.queued = append(b.queued, nativeEvent{id, key, pressed})
	start := !b.dispatching
	if start {
		b.dispatching = true
	}
	b.mu.Unlock()
	if start {
		go b.drain()
	}
}
func (b *Backend) drain() {
	for {
		b.mu.Lock()
		if b.closed.Load() || len(b.queued) == 0 {
			b.queued = nil
			b.dispatching = false
			b.mu.Unlock()
			return
		}
		event := b.queued[0]
		b.queued = b.queued[1:]
		current, valid := b.identities[event.identity]
		b.mu.Unlock()
		if valid && current == event.key && !b.closed.Load() && b.options.Event != nil {
			b.options.Event(Event{event.key, event.pressed})
		}
	}
}
func (b *Backend) Close(ctx context.Context) error {
	b.closed.Store(true)
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case b.effect <- struct{}{}:
		defer b.release()
	case <-ctx.Done():
		return ctx.Err()
	}
	if b.nativeClosed {
		return nil
	}
	if err := b.platform.close(ctx); err != nil {
		return err
	}
	b.nativeClosed = true
	b.mu.Lock()
	clear(b.active)
	clear(b.identities)
	b.queued = nil
	b.mu.Unlock()
	return nil
}

// NativeState is host-private copied observation metadata, never a JS binding
// or a source of caller authority. No native pointers escape the AppKit turn.
type NativeRegistration struct {
	Identity      uint64
	Key           HotKey
	Kind          string
	ReferenceLive bool
}
type NativeState struct {
	Owner                          uint64
	Handler, MediaTap, MediaSource bool
	Registrations                  []NativeRegistration
}

func (b *Backend) State(ctx context.Context) (NativeState, error) {
	if err := b.acquire(ctx); err != nil {
		return NativeState{}, err
	}
	defer b.release()
	raw, err := b.platform.execute(ctx, "state", nil)
	if err != nil {
		return NativeState{}, err
	}
	var state NativeState
	err = json.Unmarshal(raw, &state)
	return state, err
}
