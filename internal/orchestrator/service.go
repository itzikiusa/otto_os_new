//go:build darwin || linux

package orchestrator

import (
	"context"
	"strings"
	"time"
)

// Orchestrator uses the genuine fresh PTY runner by default. Only the explicit
// host-captured source E2E mode selects the deterministic offline protocol.
type Orchestrator struct{ runner *Runner }

func NewOrchestrator(runner *Runner) *Orchestrator { return &Orchestrator{runner: runner} }

// OfflineE2E is the explicit source test mode captured by the runner's host.
func (o *Orchestrator) OfflineE2E() bool {
	return o != nil && o.runner != nil && o.runner.options.OfflineE2E
}
func (o *Orchestrator) RunAgent(ctx context.Context, prompt, cwd string, model *string, noProgress time.Duration) (string, error) {
	return o.runner.RunPrompt(ctx, prompt, cwd, model, noProgress)
}
func (o *Orchestrator) RunAgentUntrusted(ctx context.Context, prompt string, model *string, noProgress time.Duration) (string, error) {
	return o.runner.RunAgentUntrusted(ctx, prompt, model, noProgress)
}
func (o *Orchestrator) plannerTurn(ctx context.Context, prompt, cwd string) (string, error) {
	model := PlannerModel
	return o.runner.RunPrompt(ctx, prompt, cwd, &model, PlannerNoProgress)
}
func (o *Orchestrator) OptimizePrompt(ctx context.Context, text, cwd string) (string, error) {
	reply, e := o.plannerTurn(ctx, "Rewrite the following instruction to be a precise, unambiguous prompt for a coding agent. Reply with ONLY the rewritten prompt.\n\n"+text, cwd)
	return strings.TrimSpace(reply), e
}
func (o *Orchestrator) Orchestrate(ctx context.Context, request OrchestrateRequest, workspace Context) (OrchestrateResponse, error) {
	var optimized *string
	if request.Optimize {
		if text, e := o.OptimizePrompt(ctx, request.Text, workspace.CWD); e == nil && strings.TrimSpace(text) != "" {
			optimized = &text
		}
	}
	input := request.Text
	if optimized != nil {
		input = *optimized
	}
	reply, e := o.plannerTurn(ctx, BuildPlanPrompt(input, workspace), workspace.CWD)
	var plan ActionPlan
	if e == nil {
		plan, e = ParsePlan(reply)
		if e == nil {
			e = ValidatePlan(plan, workspace, workspace.AllowedProviders())
		}
	}
	if e != nil {
		// Never start a fallback after owner cancellation. Root host validates a
		// confirmed client plan against fresh scoped context again before effects.
		if ctx.Err() != nil {
			return OrchestrateResponse{}, ctx.Err()
		}
		if request.AIFallback && request.FocusedSessionID != nil {
			return OrchestrateResponse{Plan: ActionPlan{{Kind: RunCommand, SessionID: *request.FocusedSessionID, Text: request.Text}}, OptimizedText: optimized}, nil
		}
		return OrchestrateResponse{}, e
	}
	return OrchestrateResponse{Plan: plan, OptimizedText: optimized}, nil
}
