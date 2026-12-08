package automation

import (
	"context"
	"otto/internal/core"
	"otto/internal/workflows"
)

// ReapInterrupted is an explicit pre-serving boot operation. It never launches
// a workflow again: only its already-linked outcome waiter is reattached. It
// must finish before new runs are admitted; constructor does not call it.
func (s *ScheduledService) ReapInterrupted(ctx context.Context) (reaped int64, reattached int, e error) {
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		return 0, 0, internal("scheduled-task service is closed")
	}
	if s.recovering || len(s.claims) > 0 {
		s.mu.Unlock()
		return 0, 0, core.Error{Kind: core.Conflict, Detail: "scheduled-task recovery requires idle startup admission"}
	}
	s.recovering = true
	s.admissions.Add(1)
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.recovering = false; s.mu.Unlock(); s.admissions.Done() }()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer func() { stop(); cancel() }()
	reaped, e = s.o.Tasks.ReapRunning(ctx)
	if e != nil {
		return
	}
	runs, e := s.o.Tasks.ListRunningWorkflowHandoffs(ctx)
	if e != nil {
		return reaped, 0, e
	}
	for _, run := range runs {
		if e = ctx.Err(); e != nil {
			return
		}
		task, readError := s.o.Tasks.GetRunTaskForRecovery(ctx, run.ID)
		if readError != nil {
			s.recordFinish(run.ID, FinishRun{Status: "error", Error: stringPointer("interrupted by daemon restart: " + readError.Error() + "; delivery and schedule settlement skipped"), WorkflowRunID: run.WorkflowRunID})
			continue
		}
		// Reading an existing outcome needs no StartAdmitted/headless/skill/CWD
		// provisioning capability. Configured missing proof/delivery cannot be
		// silently declared successful during recovery either.
		if task.AttachProof && s.o.Proof == nil || DestinationKind(task.Destination) != "none" && s.o.Delivery == nil {
			s.recordFinish(run.ID, FinishRun{Status: "error", Error: stringPointer("interrupted by daemon restart: configured proof or delivery service is unavailable; delivery and schedule settlement skipped"), WorkflowRunID: run.WorkflowRunID})
			continue
		}
		name := task.Name
		if task.WorkflowID != nil {
			if wf, err := workflows.NewStore(s.o.Tasks.store).Get(ctx, *task.WorkflowID); err == nil {
				name = wf.Name
			}
		}
		runCtx, runCancel := context.WithCancel(s.ctx)
		control := &scheduledControl{ctx: runCtx, cancel: runCancel}
		s.mu.Lock()
		s.claims[task.ID] = true
		s.controls[run.ID] = control
		s.workers.Add(1)
		s.mu.Unlock()
		s.launch(task, run, run.Trigger, control, &name)
		reattached++
	}
	return
}
func stringPointer(v string) *string { return &v }
