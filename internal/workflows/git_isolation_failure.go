package workflows

import "context"

func (s *Service) failGitIsolation(ctx context.Context, r *WorkflowRun, prior []NodeRunState, message string) {
	if len(prior) > 0 {
		r.Nodes = cloneStates(prior)
	} else {
		for i := range r.Nodes {
			r.Nodes[i].Status = NodeSkipped
		}
	}
	revision, e := s.o.Store.UpdateRunIf(ctx, r.ID, []RunStatus{RunPending, RunRunning}, RunError, r.Nodes, &message, true)
	if e == nil && revision != nil {
		r.observeTerminal(RunError)
		r.Status = RunError
		r.Rev = *revision
		s.emit(*r, nil)
	}
}
