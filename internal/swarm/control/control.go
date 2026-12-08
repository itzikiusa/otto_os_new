// Package control holds the shared Swarm operation and cancellation registries.
// The runtime owns killing the returned handles' tracked sessions and settling
// database rows; signaling alone never claims that work has drained.
package control

import (
	"context"
	"sync"
	"sync/atomic"

	"otto/internal/core"
	"otto/internal/keyedlocks"
)

// CancelState is one source cancellation generation. Session order and duplicate
// entries are preserved, as in the source Vec; callers receive an owned snapshot.
type CancelState struct {
	cancelled atomic.Bool
	mu        sync.Mutex
	sessions  []string
}

func Detached() *CancelState           { return &CancelState{sessions: []string{}} }
func (c *CancelState) Cancelled() bool { return c.cancelled.Load() }
func (c *CancelState) Signal()         { c.cancelled.Store(true) }
func (c *CancelState) Track(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sessions = append(c.sessions, id)
}
func (c *CancelState) Sessions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.sessions...)
}

type verification struct {
	cancel     *CancelState
	dev, swarm string
}

// State is shared by service and runtime. New creates isolated ownership for a
// host/test; Process is the source process-global registry for normal hosts.
type State struct {
	mu     sync.Mutex
	gates  *keyedlocks.Locks[string]
	meta   map[string]*CancelState
	verify map[string]verification
}

func New() *State {
	return &State{gates: keyedlocks.New[string](), meta: map[string]*CancelState{}, verify: map[string]verification{}}
}

var process = New()

func Process() *State { return process }
func (s *State) Operation(ctx context.Context, id string) (func(), error) {
	guard, e := s.gates.Lock(ctx, id)
	if e != nil {
		return nil, e
	}
	return guard.Close, nil
}
func (s *State) OperationKeys() int     { return s.gates.Len() }
func metaKey(swarm, kind string) string { return swarm + "\x00" + kind }

// MetaTurn.Close releases only this generation, including after a legacy EndMeta
// followed by a replacement. It does not cancel the task that owns the turn.
type MetaTurn struct {
	Cancel *CancelState
	state  *State
	key    string
	once   sync.Once
}

func (s *State) AdmitMeta(swarm, kind string) (*MetaTurn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := metaKey(swarm, kind)
	if _, ok := s.meta[key]; ok {
		return nil, &core.Error{Kind: core.Conflict, Detail: kind + " is already running for this swarm"}
	}
	c := Detached()
	s.meta[key] = c
	return &MetaTurn{Cancel: c, state: s, key: key}, nil
}
func (t *MetaTurn) Close() {
	t.once.Do(func() {
		s := t.state
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.meta[t.key] == t.Cancel {
			delete(s.meta, t.key)
		}
	})
}
func (s *State) EndMeta(swarm, kind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.meta, metaKey(swarm, kind))
}

// SignalMeta retains slots until their owning turns drain. Source Stop targets
// only plan/recruit, even though admission accepts other kind strings.
func (s *State) SignalMeta(swarm string, kind *string) []*CancelState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*CancelState{}
	for _, k := range []string{"plan", "recruit"} {
		if kind != nil && *kind != k {
			continue
		}
		if c := s.meta[metaKey(swarm, k)]; c != nil {
			c.Signal()
			out = append(out, c)
		}
	}
	return out
}

type VerificationTurn struct {
	Cancel *CancelState
	state  *State
	task   string
	once   sync.Once
}

func (s *State) AdmitVerification(task, dev, swarm string) (*VerificationTurn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.verify[task]; ok {
		return nil, false
	}
	c := Detached()
	s.verify[task] = verification{c, dev, swarm}
	return &VerificationTurn{Cancel: c, state: s, task: task}, true
}
func (t *VerificationTurn) Close() {
	t.once.Do(func() {
		s := t.state
		s.mu.Lock()
		defer s.mu.Unlock()
		if h, ok := s.verify[t.task]; ok && h.cancel == t.Cancel {
			delete(s.verify, t.task)
		}
	})
}
func (s *State) IsVerifying(task string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.verify[task]
	return ok
}
func (s *State) AgentUnderVerification(agent string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, h := range s.verify {
		if h.dev == agent {
			return true
		}
	}
	return false
}
func (s *State) InvalidateTask(task string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h, ok := s.verify[task]; ok {
		h.cancel.Signal()
	}
}
func (s *State) TakeVerification(task string) *CancelState {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.verify[task]
	if !ok {
		return nil
	}
	delete(s.verify, task)
	h.cancel.Signal()
	return h.cancel
}
func (s *State) TakeSwarmVerifications(swarm string) []*CancelState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*CancelState{}
	for id, h := range s.verify {
		if h.swarm == swarm {
			delete(s.verify, id)
			h.cancel.Signal()
			out = append(out, h.cancel)
		}
	}
	return out
}
