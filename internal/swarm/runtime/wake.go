package runtime

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"otto/internal/events"
)

const SafetyTick = 60 * time.Second
const MinGap = 2 * time.Second

type wakeBell struct {
	permit chan struct{}
	users  int
}

// WakeRegistry is one daemon host's source bell registry and single bus listener.
// Unlike the detached source listener, Close explicitly cancels and joins it.
// Construction is inert; EnsureListener subscribes before its worker starts.
type WakeRegistry struct {
	mu              sync.Mutex
	bells           map[string]*wakeBell
	bus             *events.Bus
	ctx             context.Context
	cancel          context.CancelFunc
	started, closed bool
	done            chan struct{}
	once            sync.Once
}

func NewWakeRegistry(parent context.Context, bus *events.Bus) (*WakeRegistry, error) {
	if parent == nil || bus == nil {
		return nil, fmt.Errorf("swarm wake registry requires parent and actual bus")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &WakeRegistry{bells: map[string]*wakeBell{}, bus: bus, ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}

type BellGuard struct {
	registry *WakeRegistry
	id       string
	bell     *wakeBell
	once     sync.Once
}

func (r *WakeRegistry) Register(id string) (*BellGuard, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return nil, fmt.Errorf("swarm wake registry closed")
	}
	bell := r.bells[id]
	if bell == nil {
		bell = &wakeBell{permit: make(chan struct{}, 1)}
		r.bells[id] = bell
	}
	bell.users++
	return &BellGuard{registry: r, id: id, bell: bell}, nil
}
func (g *BellGuard) Close() {
	g.once.Do(func() {
		r := g.registry
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.bells[g.id] == g.bell {
			g.bell.users--
			if g.bell.users == 0 {
				delete(r.bells, g.id)
			}
		}
	})
}
func ring(b *wakeBell) {
	select {
	case b.permit <- struct{}{}:
	default:
	}
}
func (r *WakeRegistry) Poke(id string) {
	r.mu.Lock()
	bell := r.bells[id]
	r.mu.Unlock()
	if bell != nil {
		ring(bell)
	}
}
func (r *WakeRegistry) pokeAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range r.bells {
		ring(b)
	}
}
func (r *WakeRegistry) HasBell(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bells[id] != nil
}
func swarmOf(event events.Event) (string, bool) {
	if event == nil {
		return "", false
	}
	switch e := event.Clone().(type) {
	case events.SwarmTaskUpdated:
		return e.SwarmID, true
	case events.SwarmRunUpdated:
		return e.SwarmID, true
	case events.SwarmStatus:
		return e.SwarmID, true
	case events.SwarmGoalUpdated:
		return e.SwarmID, true
	case events.SwarmProjectCleared:
		return e.SwarmID, true
	default:
		return "", false
	}
}
func (r *WakeRegistry) EnsureListener() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return fmt.Errorf("swarm wake registry closed")
	}
	if r.started {
		return nil
	}
	r.started = true
	subscription := r.bus.Subscribe()
	go func() {
		defer close(r.done)
		defer subscription.Close()
		for {
			event, e := subscription.Recv(r.ctx)
			if e == nil {
				if id, ok := swarmOf(event); ok {
					r.Poke(id)
				}
				continue
			}
			var lag *events.LaggedError
			if errors.As(e, &lag) {
				r.pokeAll()
				continue
			}
			return
		}
	}()
	return nil
}
func (r *WakeRegistry) Close() {
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		started := r.started
		if !started {
			close(r.done)
		}
		r.mu.Unlock()
	})
	<-r.done
}

// Wait reports cancellation, including the owner closing. Safety expiry is a
// tick, and an event permit waits only the remainder of the source minimum gap.
func (g *BellGuard) Wait(ctx context.Context, lastTick time.Time) bool {
	owner := g.registry.ctx
	if ctx.Err() != nil || owner.Err() != nil {
		return true
	}
	timer := time.NewTimer(SafetyTick)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-owner.Done():
		return true
	case <-timer.C:
		return ctx.Err() != nil || owner.Err() != nil
	case <-g.bell.permit:
	}
	gap := MinGap - time.Since(lastTick)
	if gap > 0 {
		wait := time.NewTimer(gap)
		defer wait.Stop()
		select {
		case <-ctx.Done():
			return true
		case <-owner.Done():
			return true
		case <-wait.C:
		}
	}
	return ctx.Err() != nil || owner.Err() != nil
}
