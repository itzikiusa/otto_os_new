package workflows

import (
	"context"
	"fmt"
)

// Recover is explicitly invoked at startup before ResumeQueued. It does not
// automatically discover or run a copied profile when constructing a Service.
// Agent done-file adoption awaits the actual managed-agent host in Phase3.
func (s *Service) Recover(ctx context.Context) (resumed, settled int, err error) {
	ctx, done, err := s.beginAdmission(ctx)
	if err != nil {
		return
	}
	defer done()
	s.recoveryMu.Lock()
	defer s.recoveryMu.Unlock()
	rows, err := s.o.Store.InterruptedRuns(ctx)
	if err != nil {
		return
	}
	for _, entry := range rows {
		if err = ctx.Err(); err != nil {
			return
		}
		run := entry.Run
		s.mu.Lock()
		owned := s.owned[run.ID]
		s.mu.Unlock()
		if owned {
			continue
		}
		if cps, e := s.o.Store.Checkpoints(ctx, run.ID); e == nil {
			run.Checkpoints = cps
		}
		var prior *RunScope
		if entry.ScopeJSON != nil {
			if scope, e := ParseRunScope([]byte(*entry.ScopeJSON)); e == nil {
				prior = &scope
			}
		}
		wf, e := s.o.Store.DefinitionForRun(ctx, run)
		if e == nil {
			_, e = s.o.Workspaces.Get(ctx, wf.WorkspaceID)
		}
		decision := ResumeDecision{}
		switch {
		case e != nil:
			decision = ResumeDecision{Kind: FailRun, Nodes: run.Nodes, Error: fmt.Sprintf("Interrupted by a daemon restart and cannot resume: %s", e)}
		case wf.OnRestart == "fail":
			decision = ResumeDecision{Kind: FailRun, Nodes: run.Nodes, Error: "Interrupted by a daemon restart; resume is disabled for this workflow (on_restart = fail) — re-run it manually."}
		case !run.WaitingApproval && run.ResumeAttempts >= MaxResumeAttempts:
			decision = ResumeDecision{Kind: FailRun, Nodes: run.Nodes, Error: fmt.Sprintf("Interrupted by a daemon restart; automatic resume exhausted after %d attempts — use \"retry from this step\" or re-run.", MaxResumeAttempts)}
		default:
			decision = ClassifyResume(wf.Graph, run, prior)
		}
		switch decision.Kind {
		case ResumeRun:
			scope, e := wire(decision.Scope)
			if e != nil {
				return resumed, settled, e
			}
			rev, e := s.o.Store.PrepareResume(ctx, run.ID, decision.Nodes, scope, !run.WaitingApproval)
			if e != nil {
				msg := "Interrupted by a daemon restart; resume bookkeeping failed — re-run the workflow."
				if _, save := s.o.Store.UpdateRun(ctx, run.ID, RunError, SettleInterruptedNodes(run.Nodes), &msg, true); save != nil {
					return resumed, settled, save
				}
				settled++
				continue
			}
			run.Status = RunPending
			run.Rev = rev
			run.Nodes = decision.Nodes
			run.WaitingApproval = false
			s.emit(run, nil)
			s.mu.Lock()
			if !s.closed && s.ctx.Err() == nil && !s.owned[run.ID] {
				s.owned[run.ID] = true
				s.queue = append(s.queue, run.ID)
				s.signal()
			}
			s.mu.Unlock()
			resumed++
		case FailRun, FinishRun:
			status := decision.Status
			nodes := decision.Nodes
			var message *string
			if decision.Error != "" {
				message = &decision.Error
			}
			if decision.Kind == FailRun {
				status = RunError
				nodes = SettleInterruptedNodes(nodes)
			}
			rev, e := s.o.Store.UpdateRun(ctx, run.ID, status, nodes, message, true)
			if e != nil {
				return resumed, settled, e
			}
			run.Status = status
			run.Nodes = nodes
			run.Rev = rev
			run.WaitingApproval = false
			s.emit(run, nil)
			settled++
		}
	}
	return
}
