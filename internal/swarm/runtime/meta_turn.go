package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/agentrun"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/swarm"
	"otto/internal/swarm/control"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
	"otto/internal/workspaces"
)

const metaStuckIdle = 240 * time.Second
const metaRunTimeout = time.Hour
const metaMaxAttempts = 3
const metaRetryBackoff = 3 * time.Second
const reserveWaitMax = 30 * time.Minute
const reserveRetry = 5 * time.Second

var activeRunStatuses = []string{"queued", "running", "waiting"}

type MetaTurnRequest struct {
	Workspace                                            workspaces.Workspace
	User                                                 identity.User
	SwarmID, AgentID, Provider, Kind, Title, CWD, Prompt string
	ProjectID, TaskID, Model                             *string
	TranscriptOK                                         func(string) bool
}

func valuePointer[T any](v T) *T      { return &v }
func nullablePointer[T any](v *T) **T { return &v }
func (h *Host) runActive(ctx context.Context, id string) bool {
	status, e := h.options.Repository.RunStatus(ctx, id)
	return e == nil && status != nil && (*status == "queued" || *status == "running" || *status == "waiting")
}
func (h *Host) runGuard(id string, cancel *control.CancelState) sessionmanager.RunGuard {
	return func(ctx context.Context) bool { return !cancel.Cancelled() && h.runActive(ctx, id) }
}

type TurnSubmit uint8

const (
	TurnSent TurnSubmit = iota
	TurnStopped
	TurnNotSent
)

func (h *Host) submitTurn(ctx context.Context, guard sessionmanager.RunGuard, id, prompt string) TurnSubmit {
	if _, ok := h.options.Manager.SubmitPromptWhile(ctx, id, prompt, sessionmanager.SubmitOptions{EchoWait: true}, guard); ok {
		return TurnSent
	}
	if !guard(ctx) || ctx.Err() != nil {
		return TurnStopped
	}
	return TurnNotSent
}
func sleepOwned(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func (h *Host) EmitRun(ctx context.Context, id string) {
	row, e := h.options.Repository.GetRun(ctx, id)
	if e != nil {
		return
	}
	if row.Kind != "recruit" {
		row.Result = nil
	}
	raw, e := swarm.MarshalModelJSON(row)
	if e == nil {
		_, _ = h.options.Events.Publish(events.SwarmRunUpdated{WorkspaceID: row.WorkspaceID, SwarmID: row.SwarmID, Run: raw})
	}
}
func (h *Host) setRun(ctx context.Context, id, status string, problem *string, finished bool) bool {
	patch := swarmrepo.RunPatch{Status: &status}
	if problem != nil {
		patch.Error = &problem
	}
	if status == "running" && !finished {
		now := chronotime.Now()
		patch.StartedAt = nullablePointer(&now)
	}
	if finished {
		now := chronotime.Now()
		patch.FinishedAt = nullablePointer(&now)
	}
	changed, e := h.options.Repository.UpdateRunIfStatus(ctx, id, activeRunStatuses, patch)
	if e != nil || changed == nil {
		return false
	}
	h.EmitRun(ctx, id)
	return true
}
func (h *Host) killTracked(ctx context.Context, cancel *control.CancelState) {
	for _, id := range cancel.Sessions() {
		_ = h.options.Manager.KillSession(ctx, id)
	}
}

// StopMeta signals the existing kind-specific handles and kills their actual
// tracked sessions. Slots remain until the turn owner releases its guard.
func (h *Host) StopMeta(ctx context.Context, swarm string, kind *string) bool {
	handles := h.options.Control.SignalMeta(swarm, kind)
	for _, cancel := range handles {
		h.killTracked(ctx, cancel)
	}
	return len(handles) != 0
}

// waitPromptLand preserves source DB-active polling without holding the swarm
// lifecycle gate during TUI/transcript readiness. Cancellation joins its reader.
func (h *Host) waitPromptLand(ctx context.Context, run, sid, cwd string) bool {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- h.ClaudePromptLanded(child, sid, cwd, 0, h.PtyTimings().PromptLandWait) }()
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case value := <-done:
			return value
		case <-ctx.Done():
			cancel()
			<-done
			return false
		case <-timer.C:
			if !h.runActive(ctx, run) {
				cancel()
				<-done
				return false
			}
		}
	}
}
func (h *Host) watchMeta(ctx context.Context, r MetaTurnRequest, runID, out string, row sessionmodel.Session, cancel *control.CancelState) (agentrun.RunOutcome, bool) {
	child, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan agentrun.RunOutcome, 1)
	go func() {
		done <- h.options.Turns.WatchForResult(child, agentrun.WatchRequest{SessionID: row.ID, Provider: r.Provider, ProviderSessionID: row.ProviderSessionID, CWD: r.CWD, OutPath: out, Timeout: metaRunTimeout, WaitingIdle: h.PtyTimings().WaitingIdle, StuckIdle: metaStuckIdle, TranscriptOK: r.TranscriptOK, OnStatus: func(status agentrun.WatchStatus) {
			next := "running"
			if status == agentrun.WatchWaiting {
				next = "waiting"
			}
			_, _ = h.options.Repository.UpdateRunIfStatus(child, runID, activeRunStatuses, swarmrepo.RunPatch{Status: &next})
			h.EmitRun(child, runID)
		}})
	}()
	timer := time.NewTicker(100 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case outcome := <-done:
			return outcome, false
		case <-ctx.Done():
			_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), row.ID)
			stop()
			<-done
			return agentrun.RunOutcome{}, true
		case <-timer.C:
			if cancel.Cancelled() {
				_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), row.ID)
				stop()
				<-done
				return agentrun.RunOutcome{}, true
			}
		}
	}
}
func (h *Host) createMetaSession(ctx context.Context, r MetaTurnRequest, id string, cancel *control.CancelState) (sessionmodel.Session, agentrun.FailReason) {
	release, e := h.options.Control.Operation(ctx, r.SwarmID)
	if e != nil {
		return sessionmodel.Session{}, agentrun.Stopped
	}
	defer release()
	if cancel.Cancelled() || !h.runActive(ctx, id) {
		return sessionmodel.Session{}, agentrun.Stopped
	}
	meta := map[string]any{"source": "swarm", "swarm_id": r.SwarmID, "swarm_run_id": id, "project_id": r.ProjectID, "kind": r.Kind}
	if r.Model != nil && strings.TrimSpace(*r.Model) != "" {
		meta["model"] = strings.TrimSpace(*r.Model)
	}
	raw, _ := json.Marshal(meta)
	row, e := h.options.Manager.Create(ctx, r.Workspace, r.User.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &r.Provider, Title: &r.Title, CWD: &r.CWD, Meta: raw}, nil)
	if e != nil {
		slog.Warn("swarm meta-agent create session failed", "error", e)
		return row, agentrun.CreateFailed
	}
	cancel.Track(row.ID)
	_, _ = h.options.Repository.UpdateRunIfStatus(ctx, id, activeRunStatuses, swarmrepo.RunPatch{SessionID: nullablePointer(&row.ID), Status: valuePointer("running")})
	h.EmitRun(ctx, id)
	return row, ""
}

// RunSwarmAgent executes the actual source plan/recruit/verify/fix turn. The
// caller owns its admitted meta/verifier guard through completion. Success leaves
// the real session open; failed retries kill tracked sessions before settlement.
func (h *Host) RunSwarmAgent(parent context.Context, r MetaTurnRequest, cancel *control.CancelState) (*string, string) {
	ctx, release, e := h.admitOperation(parent)
	if e != nil || cancel == nil {
		if release != nil {
			release()
		}
		return nil, ""
	}
	defer release()
	started := chronotime.Now()
	if abs, e := filepath.Abs(r.CWD); e == nil {
		if resolved, e := filepath.EvalSymlinks(abs); e == nil {
			r.CWD = resolved
		}
	}
	waits := r.Kind == "verify" || r.Kind == "fix"
	if swarm, e := h.options.Repository.GetSwarm(ctx, r.SwarmID); e == nil && (swarm.Status == "aborted" || swarm.PauseReason != nil && *swarm.PauseReason != "") {
		return nil, ""
	}
	var run swarmrepo.SwarmRun
	waited := time.Duration(0)
	for {
		unlock, e := h.options.Control.Operation(ctx, r.SwarmID)
		if e != nil {
			return nil, ""
		}
		if cancel.Cancelled() {
			unlock()
			return nil, ""
		}
		run, e = h.options.Repository.ReserveRun(ctx, swarmrepo.NewRun{SwarmID: r.SwarmID, WorkspaceID: r.Workspace.ID, ProjectID: r.ProjectID, TaskID: r.TaskID, AgentID: r.AgentID, Kind: r.Kind, Trigger: "manual"}, !waits)
		if e == nil {
			h.setRun(ctx, run.ID, "running", nil, false)
			unlock()
			break
		}
		unlock()
		var domain core.Error
		if errors.As(e, &domain) && domain.Kind == core.Conflict && waits && waited < reserveWaitMax {
			if !sleepOwned(ctx, reserveRetry) {
				return nil, ""
			}
			waited += reserveRetry
			continue
		}
		return nil, ""
	}
	outPath := transcript.JoinPath(h.options.TempDir, "otto-swarm-"+run.ID+".out")
	_ = os.Remove(outPath)
	var reason agentrun.FailReason
	for attempt := 0; attempt < metaMaxAttempts; attempt++ {
		if cancel.Cancelled() || ctx.Err() != nil {
			reason = agentrun.Stopped
			break
		}
		if attempt > 0 {
			if !sleepOwned(ctx, metaRetryBackoff) || cancel.Cancelled() {
				reason = agentrun.Stopped
				break
			}
		}
		row, failed := h.createMetaSession(ctx, r, run.ID, cancel)
		if failed != "" {
			reason = failed
			if failed == agentrun.Stopped {
				break
			}
			continue
		}
		guard := h.runGuard(run.ID, cancel)
		submit := h.submitTurn(ctx, guard, row.ID, r.Prompt)
		if submit == TurnStopped {
			reason = agentrun.Stopped
			break
		}
		if submit == TurnNotSent {
			reason = agentrun.Exited
			_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), row.ID)
			continue
		}
		if r.Provider == "claude" && !h.waitPromptLand(ctx, run.ID, row.ID, r.CWD) {
			submit = h.submitTurn(ctx, guard, row.ID, r.Prompt)
			if submit == TurnStopped {
				reason = agentrun.Stopped
				break
			}
			if submit == TurnNotSent {
				reason = agentrun.Exited
				_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), row.ID)
				continue
			}
			if !h.waitPromptLand(ctx, run.ID, row.ID, r.CWD) {
				reason = agentrun.Stuck
				_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), row.ID)
				continue
			}
		}
		outcome, stopped := h.watchMeta(ctx, r, run.ID, outPath, row, cancel)
		if stopped || cancel.Cancelled() || ctx.Err() != nil {
			reason = agentrun.Stopped
			_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), row.ID)
			break
		}
		if outcome.Raw != nil {
			var input, output *int64
			var cost *float64
			if totals := h.SessionUsageTotals(ctx, row.ID, &started); totals != nil {
				a, b, c := int64(totals.InputTokens), int64(totals.OutputTokens), totals.CostUSD
				input, output, cost = &a, &b, &c
			}
			_, _ = h.options.Repository.UpdateRunIfStatus(ctx, run.ID, activeRunStatuses, swarmrepo.RunPatch{TokensInput: &input, TokensOutput: &output, CostUSD: &cost})
			if h.setRun(ctx, run.ID, "done", nil, true) {
				return outcome.Raw, run.ID
			}
			return nil, run.ID
		}
		reason = outcome.Reason
		if outcome.SessionID != nil {
			_ = h.options.Manager.KillSession(context.WithoutCancel(ctx), *outcome.SessionID)
		}
	}
	status := "error"
	if reason == agentrun.Stopped || cancel.Cancelled() || ctx.Err() != nil {
		status = "stopped"
	}
	cleanup := context.WithoutCancel(ctx)
	h.killTracked(cleanup, cancel)
	var problem *string
	if reason != "" {
		v := string(reason)
		problem = &v
	}
	h.setRun(cleanup, run.ID, status, problem, true)
	return nil, run.ID
}
