package runtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"time"

	"otto/internal/agentrun"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"otto/internal/transcript"
)

const taskTurnTimeout = 20 * time.Minute
const taskWaitingIdle = 45 * time.Second
const taskStuckIdle = 180 * time.Second
const taskCancelPoll = 2 * time.Second

type TaskAttemptRequest struct {
	WorkspaceID, AgentID   string
	Owner                  swarm.TurnSession
	Provider, CWD, Title   string
	Meta                   json.RawMessage
	Prompt, OutPath, RunID string
}

// FindAgentSession uses the source targeted live-meta query. Credential identity
// is part of reuse: another person's process is never adopted for this turn.
func (h *Host) FindAgentSession(ctx context.Context, workspace, agent, user string) *string {
	kind := "agent"
	rows, e := h.options.Manager.ListLiveByMeta(ctx, workspace, &kind, "agent_id", agent)
	if e != nil {
		return nil
	}
	for _, row := range rows {
		if swarm.ReusableFor(row, agent, user) {
			return valuePointer(row.ID)
		}
	}
	return nil
}
func taskFailed(id *string, reason agentrun.FailReason) agentrun.RunOutcome {
	return agentrun.RunOutcome{SessionID: id, Reason: reason}
}
func (h *Host) taskGuard(id string, flag *atomic.Bool) sessionmanager.RunGuard {
	return func(ctx context.Context) bool { return !flag.Load() && h.runActive(ctx, id) }
}
func (h *Host) waitTaskPromptLand(ctx context.Context, run, sid, cwd string, offset uint64) bool {
	child, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan bool, 1)
	go func() { done <- h.ClaudePromptLanded(child, sid, cwd, offset, h.PtyTimings().PromptLandWait) }()
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case v := <-done:
			return v
		case <-ctx.Done():
			stop()
			<-done
			return false
		case <-timer.C:
			if !h.runActive(ctx, run) {
				stop()
				<-done
				return false
			}
		}
	}
}

// runTaskAttempt borrows the enclosing RunTurn admission and cancellation flag.
// Every asynchronous observer is cancelled and joined before it returns.
func (h *Host) runTaskAttempt(ctx context.Context, r TaskAttemptRequest, flag *atomic.Bool) agentrun.RunOutcome {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(r.Meta, &fields)
	var swarmID string
	_ = json.Unmarshal(fields["swarm_id"], &swarmID)
	release, e := h.options.Control.Operation(ctx, swarmID)
	if e != nil {
		return taskFailed(nil, agentrun.Stopped)
	}
	if flag.Load() || !h.runActive(ctx, r.RunID) {
		release()
		return taskFailed(nil, agentrun.Stopped)
	}
	reuse := h.FindAgentSession(ctx, r.WorkspaceID, r.AgentID, r.Owner.ReuseUser)
	if reuse != nil {
		existing, e := h.options.Manager.Get(ctx, *reuse)
		if e == nil && existing.CWD == r.CWD {
			_ = h.options.Manager.EnsureLive(ctx, *reuse)
			_, _ = h.options.Manager.UpdateMeta(ctx, *reuse, r.Meta)
		} else {
			_ = h.options.Manager.KillSession(ctx, *reuse)
			reuse = nil
		}
	}
	reused := reuse != nil
	var sid string
	if reused {
		sid = *reuse
	} else {
		ws, e := h.workspaces.Get(ctx, r.WorkspaceID)
		if e != nil {
			release()
			return taskFailed(nil, agentrun.CreateFailed)
		}
		row, e := h.options.Manager.Create(ctx, ws, r.Owner.Creator, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &r.Provider, Title: &r.Title, CWD: &r.CWD, Meta: r.Meta}, nil)
		if e != nil {
			// Source run.rs logs the underlying Create error before preserving
			// the public create-failed outcome; no metadata/prompt is logged.
			slog.Warn("swarm: create session", "provider", r.Provider, "error", e)
			release()
			return taskFailed(nil, agentrun.CreateFailed)
		}
		sid = row.ID
	}
	_, _ = h.options.Repository.UpdateRun(ctx, r.RunID, swarmrepo.RunPatch{SessionID: nullablePointer(&sid)})
	h.EmitRun(ctx, r.RunID)
	release()
	var offset uint64
	if row, e := h.options.Manager.Get(ctx, sid); e == nil && row.ProviderSessionID != nil {
		offset = h.TranscriptLen(r.CWD, *row.ProviderSessionID)
	}
	guard := h.taskGuard(r.RunID, flag)
	submit := func() agentrun.FailReason {
		switch h.submitTurn(ctx, guard, sid, r.Prompt) {
		case TurnStopped:
			return agentrun.Stopped
		case TurnNotSent:
			return agentrun.Exited
		default:
			return ""
		}
	}
	if reason := submit(); reason != "" {
		return taskFailed(&sid, reason)
	}
	if r.Provider == "claude" && !h.waitTaskPromptLand(ctx, r.RunID, sid, r.CWD, offset) {
		if reason := submit(); reason != "" {
			return taskFailed(&sid, reason)
		}
		if !h.waitTaskPromptLand(ctx, r.RunID, sid, r.CWD, offset) {
			return taskFailed(&sid, agentrun.Stuck)
		}
	}
	var psid *string
	if row, e := h.options.Manager.Get(ctx, sid); e == nil {
		psid = row.ProviderSessionID
	}
	var valid func(string) bool = swarm.TurnResultOK
	if reused {
		valid = nil
	}
	child, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan agentrun.RunOutcome, 1)
	go func() {
		done <- h.options.Turns.WatchForResult(child, agentrun.WatchRequest{SessionID: sid, Provider: r.Provider, ProviderSessionID: psid, CWD: r.CWD, OutPath: r.OutPath, Timeout: taskTurnTimeout, WaitingIdle: taskWaitingIdle, StuckIdle: taskStuckIdle, TranscriptOK: valid})
	}()
	var tail *transcript.ClaudeTail
	if reused && r.Provider == "claude" && psid != nil {
		tail = h.ClaudeTurnTail(h.sessionJSONLPath(r.CWD, *psid), offset)
	}
	timer := time.NewTicker(taskCancelPoll)
	defer timer.Stop()
	for {
		select {
		case outcome := <-done:
			return outcome
		case <-ctx.Done():
			stop()
			<-done
			return taskFailed(&sid, agentrun.Stopped)
		case <-timer.C:
			if flag.Load() {
				stop()
				<-done
				return taskFailed(&sid, agentrun.Stopped)
			}
			if tail != nil {
				if scan := tail.Poll(); scan != nil && scan.LastTurnText != nil && swarm.TurnResultOK(*scan.LastTurnText) {
					stop()
					<-done
					return agentrun.RunOutcome{Raw: scan.LastTurnText, SessionID: &sid}
				}
			}
		}
	}
}
