package designassist

import (
	"fmt"
	"otto/internal/agentrun"
	"otto/internal/core"
	"sort"
	"sync"
	"time"
)

const TurnHistory = 20
const ArtifactHistory = 256

type artifactRuns struct {
	busy    *string
	turns   []Turn
	touched time.Time
}
type registryState struct {
	mu    sync.Mutex
	runs  map[string]*artifactRuns
	slots agentrun.AssistSlots
}

func newRegistry() *registryState { return &registryState{runs: map[string]*artifactRuns{}} }

// The source registry/slots are process-wide. Each Runtime still owns and joins
// only its own admitted jobs; it never closes another Runtime's claims.
var processRegistry = newRegistry()

type busyGuard struct {
	id       string
	registry *registryState
	claim    *agentrun.AssistClaim
	once     sync.Once
}

func (g *busyGuard) Close() {
	if g == nil {
		return
	}
	g.once.Do(func() {
		g.registry.mu.Lock()
		if r := g.registry.runs[g.id]; r != nil {
			r.busy = nil
		}
		g.registry.pruneLocked()
		g.registry.mu.Unlock()
		g.claim.Close()
	})
}
func (r *registryState) pruneLocked() {
	if len(r.runs) <= ArtifactHistory {
		return
	}
	type old struct {
		id string
		at time.Time
	}
	inactive := []old{}
	for id, v := range r.runs {
		if v.busy == nil {
			inactive = append(inactive, old{id, v.touched})
		}
	}
	excess := len(inactive) - ArtifactHistory
	if excess <= 0 {
		return
	}
	sort.Slice(inactive, func(i, j int) bool {
		if inactive[i].at.Equal(inactive[j].at) {
			return inactive[i].id < inactive[j].id
		}
		return inactive[i].at.Before(inactive[j].at)
	})
	for _, v := range inactive[:excess] {
		delete(r.runs, v.id)
	}
}
func (r *registryState) ensureLocked(id string) *artifactRuns {
	v := r.runs[id]
	if v == nil {
		v = &artifactRuns{}
		r.runs[id] = v
	}
	return v
}
func (r *registryState) tryBusy(id, what string) (*busyGuard, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.pruneLocked()
	v := r.ensureLocked(id)
	claim := r.slots.Claim(id)
	if claim == nil {
		b := "another run"
		if v.busy != nil {
			b = *v.busy
		}
		return nil, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("an agent is already working on design artifact %s (%s); wait for it to finish", id, b)}
	}
	v.busy = ptr(what)
	v.touched = time.Now()
	return &busyGuard{id: id, registry: r, claim: claim}, nil
}
func (r *registryState) busyOf(id string) *string {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.pruneLocked()
	if v := r.runs[id]; v != nil {
		return copyPtr(v.busy)
	}
	return nil
}
func (r *registryState) put(t Turn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.pruneLocked()
	v := r.ensureLocked(t.ArtifactID)
	v.touched = time.Now()
	for i, old := range v.turns {
		if old.TurnID == t.TurnID {
			v.turns[i] = cloneTurn(t)
			return
		}
	}
	v.turns = append(v.turns, cloneTurn(t))
	if len(v.turns) > TurnHistory {
		v.turns = append([]Turn(nil), v.turns[len(v.turns)-TurnHistory:]...)
	}
}
func (r *registryState) update(artifact, id string, edit func(*Turn)) *Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.pruneLocked()
	if v := r.runs[artifact]; v != nil {
		for i := range v.turns {
			if v.turns[i].TurnID == id {
				edit(&v.turns[i])
				return ptr(cloneTurn(v.turns[i]))
			}
		}
	}
	return nil
}
func (r *registryState) get(artifact, id string) *Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.pruneLocked()
	if v := r.runs[artifact]; v != nil {
		for _, t := range v.turns {
			if t.TurnID == id {
				return ptr(cloneTurn(t))
			}
		}
	}
	return nil
}
func (r *registryState) turnsFor(artifact string) []Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.pruneLocked()
	out := []Turn{}
	if v := r.runs[artifact]; v != nil {
		for i := len(v.turns) - 1; i >= 0; i-- {
			out = append(out, cloneTurn(v.turns[i]))
		}
	}
	return out
}
