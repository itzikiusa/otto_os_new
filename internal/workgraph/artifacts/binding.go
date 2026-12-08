package artifacts

import "otto/internal/workgraph"

// AvailableFor checks the captured graph authority and current owned lifetime;
// it does not register artifacts, query state or change admission.
func (m *Mirror) AvailableFor(service *workgraph.Service) bool {
	if m == nil || service == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && m.ctx != nil && m.ctx.Err() == nil && m.service == service
}
