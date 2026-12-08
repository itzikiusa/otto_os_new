package workflows

import "context"

// RequestSkipNode marks the captured running node, never whichever later step
// happens to be running when a channel control reaches the service. The trusted
// caller also checks the frozen definition for human_approval, as source chat.rs.
func (s *Service) RequestSkipNode(ctx context.Context, id, node string) (bool, error) {
	ctx, done, err := s.beginAdmission(ctx)
	if err != nil {
		return false, err
	}
	defer done()
	run, err := s.o.Store.GetRun(ctx, id)
	if err != nil {
		return false, err
	}
	if run.Status != RunRunning {
		return false, nil
	}
	if run.WaitingApproval {
		return false, invalid("an approval step must be approved or rejected")
	}
	for _, current := range run.Nodes {
		if current.NodeID == node && current.Status == NodeRunning {
			s.mu.Lock()
			s.skips[id] = node
			s.mu.Unlock()
			return true, nil
		}
	}
	return false, nil
}
