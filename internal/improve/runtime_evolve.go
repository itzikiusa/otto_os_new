package improve

import (
	"context"
	"otto/internal/core"
	"otto/internal/events"
	"time"
)

// EvolveSession analyzes one session's new evidence without changing its
// workspace cron timestamps. Core callers own authorization, as in the source.
func (e *Engine) EvolveSession(ctx context.Context, sessionID string) (string, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	row, err := e.sessions.Get(ctx, sessionID)
	if err != nil {
		return "", err
	}
	run, err := e.repo.createRunForTrigger(ctx, row.WorkspaceID, TriggerLive)
	if err != nil {
		return "", err
	}
	if err = e.executeEvolveAndSettle(ctx, run.ID, row.WorkspaceID, sessionID); err != nil {
		return "", err
	}
	return run.ID, nil
}

// ExecuteEvolveSession completes a real pre-created row (the HTTP handler must
// durably create it before returning its ID and handing off owned work).
func (e *Engine) ExecuteEvolveSession(ctx context.Context, runID, workspace, sessionID string) error {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return err
	}
	defer done()
	return e.executeEvolveAndSettle(ctx, runID, workspace, sessionID)
}
func (e *Engine) executeEvolveAndSettle(ctx context.Context, runID, workspace, sessionID string) error {
	err := e.executeEvolveBody(ctx, runID, workspace, sessionID)
	return e.settleUnfinished(ctx, workspace, runID, err)
}
func (e *Engine) settleUnfinished(ctx context.Context, workspace, runID string, result error) error {
	if result != nil {
		// Cancellation does not relinquish owned SQL settlement/lease retirement.
		// The admitted operation and Close both join this work before Store shutdown.
		cleanup := context.WithoutCancel(ctx)
		row, err := e.repo.getRun(cleanup, runID)
		if err != nil || row.Status == "running" {
			detail := result.Error()
			if err := e.repo.finishRun(cleanup, runID, "failed", "", 0, 0, 0, &detail); err == nil {
				e.emitFinished(workspace, runID, "failed", 0, 0)
			}
		}
	}
	return result
}
func (e *Engine) executeEvolveBody(ctx context.Context, runID, workspace, sessionID string) error {
	row, err := e.sessions.Get(ctx, sessionID)
	if err != nil {
		return err
	}
	if row.WorkspaceID != workspace {
		return core.Error{Kind: core.Forbidden, Detail: "session belongs to another workspace"}
	}
	source := "session:" + sessionID
	claim, err := e.repo.claimEvidence(ctx, source)
	if err != nil {
		return err
	}
	if claim == nil {
		return e.skipEvolve(ctx, runID, workspace, "analysis already in progress")
	}
	var checkpoint *string
	result := func() error {
		ws, err := e.workspaces.Get(ctx, workspace)
		if err != nil {
			return err
		}
		cfg := cfgForWorkspace(ws)
		batch, err := e.collectEvidence(ctx, row, []byte(claim.checkpoint), cfg.LookbackHours)
		if err != nil {
			return err
		}
		if batch.Digest != nil {
			err = e.executeEvolveDigest(ctx, runID, workspace, *batch.Digest)
		} else {
			err = e.skipEvolve(ctx, runID, workspace, "no new evidence")
		}
		if err != nil {
			return err
		}
		run, err := e.repo.getRun(context.WithoutCancel(ctx), runID)
		if err != nil {
			return err
		}
		if run.Status != "failed" {
			v := string(batch.Checkpoint)
			checkpoint = &v
		}
		return nil
	}()
	// Source checkpoint persistence errors supersede the original body result.
	if err := e.repo.finishEvidence(context.WithoutCancel(ctx), source, claim.token, checkpoint); err != nil {
		return err
	}
	return result
}
func (e *Engine) skipEvolve(ctx context.Context, runID, workspace, why string) error {
	if err := e.repo.finishRun(ctx, runID, "skipped", why, 0, 0, 0, nil); err != nil {
		return err
	}
	e.emitFinished(workspace, runID, "skipped", 0, 0)
	return nil
}
func (e *Engine) executeEvolveDigest(ctx context.Context, runID, workspace string, digest SessionDigest) error {
	ws, err := e.workspaces.Get(ctx, workspace)
	if err != nil {
		return err
	}
	cfg := cfgForWorkspace(ws)
	e.publish(events.ImprovementRunStarted{WorkspaceID: ws.ID, RunID: runID})
	prompt := buildDigestPrompt(loadSkillInstructions(ws.RootPath), ws.Name, []SessionDigest{digest}, readCandidateSkills(ws.RootPath, e.o.LibraryRoot, digest.SkillsUsed), readMemory(ws.RootPath, e.o.Home), cfg.SkillAllowlist)
	prompt += "\n\nNOTE: This is a LIVE review of NEW recent evidence since the last successful analysis. Focus narrowly on improving the skill(s) THIS one session used. Be conservative — only propose a change you have clear evidence for from this interaction.\n"
	providers := EffectiveProviders(cfg.Providers)
	provider := providers[0]
	turnCtx, cancel := context.WithTimeout(ctx, 600*time.Second)
	proposal, produceErr := e.o.Producer.Produce(turnCtx, prompt, ws.RootPath, provider)
	timedOut := turnCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil
	cancel()
	if timedOut {
		produceErr = internalError("learning analysis timed out")
	}
	cleanup := context.WithoutCancel(ctx)
	if produceErr != nil {
		detail := produceErr.Error()
		if err := e.repo.finishRun(cleanup, runID, "failed", "", 1, 0, 0, &detail); err != nil {
			return err
		}
		e.emitFinished(ws.ID, runID, "failed", 0, 0)
		return nil
	}
	applied, pending := e.processProposalEdits(ctx, ws.RootPath, ws.ID, runID, proposal.Edits, cfg)
	if err := e.repo.finishRun(cleanup, runID, "done", proposal.RunSummary, 1, applied, pending, nil); err != nil {
		return err
	}
	e.emitFinished(ws.ID, runID, "done", applied, pending)
	e.publish(events.ImprovementUpdated{Kind: "run_finished", ID: &runID})
	return nil
}
