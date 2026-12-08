package activityruntime

import (
	"otto/internal/events"
	"otto/internal/state"
)

func (p *ProofGate) UsesStore(s *state.Store) bool {
	return p != nil && p.proof != nil && !nilProofGateGitHost(p.gitHost) && s != nil && p.proof.UsesEvents(p.events) && p.proof.UsesStore(s) && p.gitHost.UsesStore(s)
}
func (p *ProofGate) UsesEvents(b *events.Bus) bool {
	return p != nil && b != nil && p.events == b && p.proof != nil && p.proof.UsesEvents(b)
}
func (p *ProofGate) Available() bool {
	if p == nil || p.ctx == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && p.ctx.Err() == nil
}
