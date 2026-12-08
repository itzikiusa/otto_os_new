package workflows

import (
	"context"
	"encoding/json"
)

// StartTrigger owns admission and enqueue for a saved event or webhook. A run
// committed during shutdown remains pending for explicit startup recovery.
func (s *Service) StartTrigger(ctx context.Context, captured WorkflowTrigger, workflow Workflow, input json.RawMessage) (*WorkflowRun, error) {
	ctx, done, err := s.beginAdmission(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if _, err = s.o.Workspaces.Get(ctx, workflow.WorkspaceID); err != nil {
		return nil, err
	}
	run, err := s.o.Triggers.ClaimImmediateRun(ctx, captured, workflow, input)
	if err != nil || run == nil {
		return nil, err
	}
	if ctx.Err() == nil {
		s.enqueueCommittedRun(run.ID, nil)
	}
	return run, nil
}

// StartAdmitted schedules exactly one child already committed by a trusted host
// transaction (for example a scheduled-task handoff). It never inserts a second
// run or replaces persisted input/identity/version/scope, and never resumes other
// durable rows. Interrupted rows belong to explicit Recover, not this boundary.
func (s *Service) StartAdmitted(ctx context.Context, id string) (WorkflowRun, error) {
	ctx, done, e := s.beginAdmission(ctx)
	if e != nil {
		return WorkflowRun{}, e
	}
	defer done()
	if e = ctx.Err(); e != nil {
		return WorkflowRun{}, e
	}
	run, e := s.o.Store.GetRun(ctx, id)
	if e != nil {
		return run, e
	}
	s.mu.Lock()
	owned := s.owned[id]
	s.mu.Unlock()
	if owned {
		return run, nil
	}
	if run.Status != RunPending || len(run.Nodes) != 0 {
		return run, conflict("only a committed pristine pending workflow run can be admitted")
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, run)
	if e != nil {
		return run, e
	}
	if wf.WorkspaceID != run.WorkspaceID {
		return run, conflict("workflow run workspace differs from its definition")
	}
	if _, e = s.o.Workspaces.Get(ctx, run.WorkspaceID); e != nil {
		return run, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return run, conflict("workflow service is shutting down")
	}
	if e = ctx.Err(); e != nil {
		return run, e
	}
	if !s.owned[id] {
		s.owned[id] = true
		s.queue = append(s.queue, id)
		s.signal()
	}
	// The worker re-reads durable status and wins Pending->Running CAS. A cancel
	// committed after the snapshot above therefore cannot be resurrected here.
	return run, nil
}
