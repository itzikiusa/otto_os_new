package sessionmanager

import "context"

// Caller holds captureMu through selection and persistence. The repository
// checks only candidate IDs using its existing provider-ID index, across every
// workspace/provider/archive/status exactly as the historical full-ID query.
func (m *Manager) claimedCaptureCandidates(ctx context.Context, candidates []captureCandidate) (map[string]bool, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	ids := make([]string, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.sid
	}
	claims, err := m.repo.ClaimedProviderSessionIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	claimed := make(map[string]bool, len(claims))
	for _, id := range claims {
		claimed[id] = true
	}
	return claimed, nil
}
