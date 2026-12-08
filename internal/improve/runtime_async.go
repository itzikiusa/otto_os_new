package improve

import (
	"context"
	"otto/internal/core"
	"otto/internal/sessionmodel"
)

// The HTTP handoff transfers the already-admitted task to the engine before
// returning its durable row. Close can never miss an accepted queued worker.
func (e *Engine) queueWorkspaceRun(ctx context.Context, workspace string) (Run, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	busy, err := e.repo.hasRunning(ctx, workspace)
	if err != nil {
		done()
		return Run{}, err
	}
	if busy {
		done()
		return Run{}, core.Error{Kind: core.Conflict, Detail: "a run is already in progress"}
	}
	row, err := e.repo.createRunForTrigger(ctx, workspace, TriggerManual)
	if err != nil {
		done()
		return Run{}, err
	}
	go func() { defer done(); _ = e.executeWorkspaceAndSettle(e.ctx, row.ID, workspace, nil, nil) }()
	return publicRun(row), nil
}
func (e *Engine) queueSessionEvolve(ctx context.Context, session sessionmodel.Session) (Run, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return Run{}, err
	}
	if session.Status != sessionmodel.Running && session.Status != sessionmodel.Working && session.Status != sessionmodel.Idle {
		done()
		return Run{}, core.Error{Kind: core.Invalid, Detail: "session must be live (running/working/idle) to trigger an evolve pass"}
	}
	busy, err := e.repo.hasRunning(ctx, session.WorkspaceID)
	if err != nil {
		done()
		return Run{}, err
	}
	if busy {
		done()
		return Run{}, core.Error{Kind: core.Conflict, Detail: "an improvement run is already in progress for this workspace"}
	}
	row, err := e.repo.createRunForTrigger(ctx, session.WorkspaceID, TriggerLive)
	if err != nil {
		done()
		return Run{}, err
	}
	go func() { defer done(); _ = e.executeEvolveAndSettle(e.ctx, row.ID, session.WorkspaceID, session.ID) }()
	return publicRun(row), nil
}
