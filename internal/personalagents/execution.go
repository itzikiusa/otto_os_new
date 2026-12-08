package personalagents

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/automation"
	"otto/internal/core"
	"otto/internal/personalagentsrepo"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"strings"
)

func (e *Engine) execute(ctx context.Context, a personalagentsrepo.PersonalAgent, id, directive string, plan RunPlan) (execOutcome, error) {
	cwd, err := e.ensureWorkspace(ctx, a)
	if err != nil {
		return execOutcome{}, err
	}
	notes, _, err := e.repo.Context(ctx, a.ID)
	if err != nil {
		return execOutcome{}, err
	}
	prompt := WithUserContext(WrapPrompt(a.Name, directive), notes)
	if plan.ReadOnly {
		prompt = ReadOnlyPreamble(prompt)
	}
	var model *string
	if strings.TrimSpace(a.Model) != "" {
		v := a.Model
		model = &v
	}
	release, err := e.o.Pool.Acquire(ctx)
	if err != nil {
		return execOutcome{}, err
	}
	defer release()
	headless := e.o.Isolated || a.CreatedBy == nil || *a.CreatedBy == ""
	if headless {
		if !e.o.Isolated && strings.TrimSpace(a.Provider) != "" && strings.TrimSpace(a.Provider) != "claude" {
			return execOutcome{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("personal agent '%s' uses provider '%s' but has no owner to open a session under; non-claude providers require an owning user", a.Name, a.Provider)}
		}
		report, err := e.o.Orchestrator.RunAgent(ctx, prompt, cwd, model, RunNoProgress)
		if err != nil {
			return execOutcome{}, err
		}
		return execOutcome{report: report, summary: automation.ExtractSummary(report), attempts: 1}, nil
	}
	out, err := e.runSession(ctx, a, id, *a.CreatedBy, cwd, prompt, plan)
	if err != nil {
		return execOutcome{}, err
	}
	return out, nil
}
func (e *Engine) runSession(ctx context.Context, a personalagentsrepo.PersonalAgent, id, owner, cwd, prompt string, plan RunPlan) (execOutcome, error) {
	ws, err := workspaces.New(e.o.Store).Get(ctx, a.WorkspaceID)
	if err != nil {
		return execOutcome{}, err
	}
	outPath := transcript.JoinPath(DefaultAgentDir(e.o.DataDir, a.ID), safeComponent(id)+".report.md")
	if parent := transcript.ParentPath(outPath); parent != nil {
		_ = os.MkdirAll(*parent, 0777)
	}
	_ = os.Remove(outPath)
	defer os.Remove(outPath)
	augmented := automation.AugmentReportPrompt(prompt, outPath)
	var captured *string
	var attempts int64
	result := e.o.Turns.RunWithRecovery(ctx, MaxAttempts, retryBackoff[:], nil, func(ctx context.Context, _ uint32) agentrun.RunOutcome {
		attempts++
		_ = os.Remove(outPath)
		metadata := map[string]any{"source": "personal_agent", "personal_agent": a.ID, "run_id": id, "browser": a.Browser && !plan.ReadOnly, "agent_mode": plan.Mode, "read_only": plan.ReadOnly, "work": map[string]string{"origin": "personal_agent"}}
		if strings.TrimSpace(a.Model) != "" {
			metadata["model"] = strings.TrimSpace(a.Model)
		}
		raw, _ := json.Marshal(metadata)
		title := "Agent: " + a.Name
		provider := a.Provider
		// Creation is retained even after Stop, so its exact process can be retired
		// before this owned operation releases its admission or scratch artifact.
		setup := context.WithoutCancel(ctx)
		row, err := e.o.Manager.Create(setup, ws, owner, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, Title: &title, CWD: &cwd, Meta: raw}, nil)
		if err != nil {
			return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
		}
		if err = e.repo.SetRunSession(setup, id, row.ID); err != nil {
			_ = e.o.Manager.KillSession(setup, row.ID)
			return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
		}
		if ctx.Err() != nil {
			_ = e.o.Manager.KillSession(setup, row.ID)
			return agentrun.RunOutcome{Reason: agentrun.CreateFailed}
		}
		sid := row.ID
		captured = &sid
		// The host source deliberately selects legacy submit here; the watcher is
		// authoritative for whether the turn produced a valid result.
		_ = e.o.Manager.SubmitPrompt(ctx, sid, augmented, sessionmanager.SubmitOptions{})
		return e.o.Turns.WatchForResult(ctx, agentrun.WatchRequest{SessionID: sid, Provider: a.Provider, ProviderSessionID: row.ProviderSessionID, CWD: cwd, OutPath: outPath, Timeout: RunNoProgress, WaitingIdle: WaitingIdle, StuckIdle: StuckIdle, TranscriptOK: func(text string) bool { return strings.TrimSpace(text) != "" }})
	})
	if result.Errored() {
		return execOutcome{}, core.Error{Kind: core.Internal, Detail: "agent run failed: " + string(result.Reason)}
	}
	report := ""
	if result.Raw != nil {
		report = *result.Raw
	}
	if strings.TrimSpace(report) == "" {
		return execOutcome{}, core.Error{Kind: core.Internal, Detail: "agent produced an empty report"}
	}
	return execOutcome{report: report, summary: automation.ExtractSummary(report), sessionID: captured, attempts: max(attempts, 1)}, nil
}
