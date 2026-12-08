package improve

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"strings"
)

func (e *Engine) RunForWorkspace(ctx context.Context, workspace string, trigger Trigger) (string, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	row, err := e.repo.createRunForTrigger(ctx, workspace, trigger)
	if err != nil {
		return "", err
	}
	if err = e.executeWorkspaceAndSettle(ctx, row.ID, workspace, nil, nil); err != nil {
		return "", err
	}
	return row.ID, nil
}
func (e *Engine) ExecuteRun(ctx context.Context, runID, workspace string, trigger Trigger) error {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return err
	}
	defer done()
	return e.executeWorkspaceAndSettle(ctx, runID, workspace, nil, nil)
}
func (e *Engine) ExecuteRunWithAutonomyProviders(ctx context.Context, runID, workspace string, trigger Trigger, autonomy Autonomy, providers []string) error {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return err
	}
	defer done()
	return e.executeWorkspaceAndSettle(ctx, runID, workspace, &autonomy, append([]string{}, providers...))
}
func (e *Engine) executeWorkspaceAndSettle(ctx context.Context, runID, workspace string, autonomy *Autonomy, providers []string) error {
	return e.settleUnfinished(ctx, workspace, runID, e.executeWorkspaceBody(ctx, runID, workspace, autonomy, providers))
}
func (e *Engine) executeWorkspaceBody(ctx context.Context, runID, workspace string, autonomy *Autonomy, providers []string) error {
	e.publish(events.ImprovementRunStarted{WorkspaceID: workspace, RunID: runID})
	ws, err := e.workspaces.Get(ctx, workspace)
	if err != nil {
		return err
	}
	cfg := cfgForWorkspace(ws)
	hours := cfg.LookbackHours
	if hours < 1 {
		hours = 1
	}
	delta, err := chronotime.DeltaSeconds(-int64(hours) * 3600)
	if err != nil {
		return err
	}
	since, err := chronotime.Now().CheckedAdd(delta)
	if err != nil {
		return err
	}
	sessions, err := e.sessions.ListActiveSince(ctx, workspace, since.RFC3339())
	if err != nil {
		return err
	}
	digests := []SessionDigest{}
	for _, session := range sessions {
		batch, err := e.collectEvidence(ctx, session, []byte("null"), cfg.LookbackHours)
		if err != nil {
			return err
		}
		if batch.Digest != nil {
			digests = append(digests, *batch.Digest)
		}
	}
	advance := func() error {
		now := chronotime.Now()
		cfg.LastRunAt = &now
		next, err := NextRun(cfg, now)
		if err != nil {
			return err
		}
		cfg.NextRunAt = &next
		return e.persistRunSchedule(context.WithoutCancel(ctx), workspace, cfg)
	}
	cleanup := context.WithoutCancel(ctx)
	if len(digests) == 0 {
		if err := advance(); err != nil {
			return err
		}
		if err := e.repo.finishRun(cleanup, runID, "skipped", "no sessions in window", 0, 0, 0, nil); err != nil {
			return err
		}
		e.emitFinished(workspace, runID, "skipped", 0, 0)
		return nil
	}
	used := []string{}
	for _, d := range digests {
		used = append(used, d.SkillsUsed...)
	}
	prompt := buildDigestPrompt(loadSkillInstructions(ws.RootPath), ws.Name, digests, readCandidateSkills(ws.RootPath, e.o.LibraryRoot, used), readMemory(ws.RootPath, e.o.Home), cfg.SkillAllowlist)
	selected := cfg.Providers
	if len(providers) > 0 {
		selected = providers
	}
	edits := []ProposedEdit{}
	summaries, failures := []string{}, []string{}
	for _, provider := range EffectiveProviders(selected) {
		proposal, err := e.o.Producer.Produce(ctx, prompt, ws.RootPath, provider)
		if err != nil {
			failures = append(failures, provider+": "+err.Error())
			continue
		}
		for _, edit := range proposal.Edits {
			if strings.TrimSpace(edit.Rationale) == "" {
				edit.Rationale = "[via " + provider + "]"
			} else {
				edit.Rationale = "[via " + provider + "] " + edit.Rationale
			}
			edits = append(edits, edit)
		}
		if summary := strings.TrimSpace(proposal.RunSummary); summary != "" {
			summaries = append(summaries, "["+provider+"] "+summary)
		}
	}
	if len(edits) == 0 && len(summaries) == 0 && len(failures) > 0 {
		if err := advance(); err != nil {
			return err
		}
		detail := strings.Join(failures, "; ")
		if err := e.repo.finishRun(cleanup, runID, "failed", "", int64(len(digests)), 0, 0, &detail); err != nil {
			return err
		}
		e.emitFinished(workspace, runID, "failed", 0, 0)
		return nil
	}
	applyCfg := cfg
	if autonomy != nil {
		applyCfg.Autonomy = *autonomy
	}
	applied, pending := e.processProposalEdits(ctx, ws.RootPath, workspace, runID, edits, applyCfg)
	if err := advance(); err != nil {
		return err
	}
	summary := strings.Join(summaries, "\n")
	if len(failures) > 0 {
		summary += "\n\n(skipped: " + strings.Join(failures, "; ") + ")"
	}
	if err := e.repo.finishRun(cleanup, runID, "done", summary, int64(len(digests)), applied, pending, nil); err != nil {
		return err
	}
	e.emitFinished(workspace, runID, "done", applied, pending)
	e.publish(events.ImprovementUpdated{Kind: "run_finished", ID: &runID})
	return nil
}

// persistRunSchedule merges only run-owned timestamps under the actual atomic
// workspace settings edit, recomputing next_run_at from the latest cadence.
func (e *Engine) persistRunSchedule(ctx context.Context, workspace string, cfg Config) error {
	var callbackErr error
	_, err := e.workspaces.EditSettingsOrdered(ctx, workspace, func(settings *any) any {
		raw, err := orderedjson.Marshal(*settings)
		if err != nil {
			callbackErr = err
			return nil
		}
		fresh := EffectiveConfig(raw)
		fresh.LastRunAt = cfg.LastRunAt
		fresh.NextRunAt = nil
		if cfg.LastRunAt != nil {
			next, err := NextRun(fresh, *cfg.LastRunAt)
			if err != nil {
				callbackErr = err
				return nil
			}
			fresh.NextRunAt = &next
		}
		value, err := writeConfigValue(*settings, fresh)
		if err != nil {
			callbackErr = err
			return nil
		}
		*settings = value
		return nil
	})
	if err != nil {
		return err
	}
	return callbackErr
}
