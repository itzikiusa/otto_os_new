package telemetrycollector

import "otto/internal/processidentity"

// DesktopPeerBinding is a readonly composition observation. It exposes only the
// actual service lifetime and exact native-pending sampler/Inspector association;
// it never changes host mode, consent, policy, cache or collector readiness.
func (s *Service) DesktopPeerBinding(inspector *processidentity.Inspector) (<-chan struct{}, bool) {
	if s == nil || inspector == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.stopContext == nil || s.hostMode != HostModeNativePending || !s.managedMode || s.managed == nil || s.sampler == nil || s.sampler.raw == nil {
		return nil, false
	}
	actual, ok := s.sampler.identity.(*processidentity.Inspector)
	if !ok || actual != inspector {
		return nil, false
	}
	return s.stopContext.Done(), true
}
