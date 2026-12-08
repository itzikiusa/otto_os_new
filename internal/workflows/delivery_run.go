package workflows

// runProgress borrows the run-owned pump; it never creates an independent
// sender. Its owner drains and joins it before terminal delivery.
func (s *Service) runProgress(runID string) *workflowProgress {
	s.mu.Lock()
	active := s.budgets[runID]
	s.mu.Unlock()
	if active == nil {
		return nil
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	return active.progress
}
