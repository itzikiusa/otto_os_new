package projector

import "otto/internal/workgraph"

// ActiveFor lets a composition owner validate and retire the bounded subscriber
// before replacing it. No rows, subscriptions or lifecycle flags are changed.
func (p *SessionProjector) ActiveFor(service *workgraph.Service) bool {
	if p == nil || service == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.closed && p.ctx != nil && p.ctx.Err() == nil && p.service == service
}
