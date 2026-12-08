package ottoserver

import (
	"context"
	"errors"
	"log/slog"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"time"
)

type forcedApproval struct{ reason, risk string }
type ottoStages struct {
	runtime               *Runtime
	credential            auth.Context
	tool, short           string
	arguments             any
	workspace             *string
	hash                  string
	audit                 mcp.NewCallLog
	repoLabel             *string
	forced                *forcedApproval
	agent                 *agentpolicy.CallingAgent
	waitSeconds           *uint64
	dangerous, tokenGrant bool
	autoRule              *mcp.AutoApproveRule
}

func (s *ottoStages) Policy(context.Context) (mcp.PolicyEffect, error) {
	return mcp.PolicyEffect{Kind: "allow"}, nil
}
func (s *ottoStages) Deny(ctx context.Context, reason string) (any, error) {
	return s.runtime.deny(ctx, &s.audit, reason), nil
}
func (s *ottoStages) ApprovalGate(ctx context.Context, _ bool) mcp.ApprovalGate {
	applies := outward.ApprovalGated(s.dangerous, false, s.tokenGrant) && s.runtime.settingBool(ctx, "mcp_require_approval_dangerous", true) && s.forced == nil
	return mcp.ApprovalGate{Needed: applies || s.forced != nil, AutoApprovable: applies}
}
func (s *ottoStages) AutoApprove(ctx context.Context) bool {
	if !outward.ToolIsDangerous(s.short) {
		return false
	}
	session := caller.CallingSession(s.credential)
	workspace := s.workspace
	if workspaceRulesNeverApply(s.short) {
		workspace = nil
	} else if workspace == nil {
		workspace = s.runtime.options.References.CallerSessionWorkspace(ctx, s.credential)
	}
	rules, e := s.runtime.auto.ListApplicable(ctx, workspace, session)
	if e != nil {
		slog.Warn("auto-approve rules unavailable, staying gated", "tool", s.short, "error", e)
		return false
	}
	s.autoRule = mcp.ResolveAutoApprove(rules, mcp.AutoApproveCall{Tool: s.short, Category: outward.ToolCategory(s.short), Irreversible: outward.ToolIsIrreversible(s.short), WorkspaceID: workspace, SessionID: session})
	if s.autoRule != nil {
		s.audit.DecisionReason = ptr(mcp.AutoApproveAuditReason(*s.autoRule))
	}
	return s.autoRule != nil
}
func (s *ottoStages) Approval(ctx context.Context) (mcp.Approval[any], error) {
	r := s.runtime
	binding := mcp.ApprovalBinding{WorkspaceID: s.workspace, Tool: s.tool, ArgsHash: s.hash, RequestedBy: ptr(s.credential.EffectiveUser.ID), Session: &mcp.SessionConstraint{SessionID: s.audit.CallerSessionID}}
	approved, e := r.approvals.FindUsable(ctx, binding)
	if e != nil {
		return mcp.Approval[any]{}, e
	}
	if approved != nil {
		used, e := r.approvals.Consume(ctx, *approved)
		if e != nil {
			return mcp.Approval[any]{}, e
		}
		if !used {
			return mcp.Approval[any]{Outcome: r.deny(ctx, &s.audit, "approval already used")}, nil
		}
		s.audit.ApprovalID = approved
		return mcp.Approval[any]{Granted: true}, nil
	}
	pending, e := r.approvals.FindPending(ctx, binding)
	if e != nil {
		return mcp.Approval[any]{}, e
	}
	if pending == nil {
		detailArgs := s.arguments
		if s.short == "api_upsert_request" {
			detailArgs = outward.RedactAPIUpsertIntent(s.arguments)
		}
		detail := outward.DangerousDetail(s.tool, detailArgs)
		if s.repoLabel != nil {
			detail += " — repo " + *s.repoLabel
		}
		risk := "dangerous"
		if s.forced != nil {
			detail = s.forced.reason + ". " + detail
			risk = s.forced.risk
		}
		expiry, _ := chronotime.FromTime(time.Now().Add(120 * time.Minute))
		expires := expiry.RFC3339()
		approval, e := r.approvals.Create(ctx, mcp.NewApproval{WorkspaceID: s.workspace, Kind: "tool_call", ServerName: ptr("otto"), Tool: ptr(s.tool), Title: "otto MCP server → " + s.tool, Detail: &detail, ArgsRedactedJSON: s.audit.ArgsRedactedJSON, ArgsHash: &s.hash, RiskLabel: &risk, RequestedBy: ptr(s.credential.EffectiveUser.ID), RequestedByKind: ptr("mcp_server"), RequestedBySessionID: s.audit.CallerSessionID, ExpiresAt: &expires})
		if e != nil {
			return mcp.Approval[any]{}, e
		}
		pending = ptr(approval.ID)
	}
	if s.agent != nil {
		r.options.AgentPolicy.Activity().RecordApprovalWaiting(s.agent.WorkspaceID, s.agent.AgentID, ptr(s.agent.SessionID), s.short, *pending)
	}
	decision, e := r.waitForDecision(ctx, *pending, s.waitSeconds)
	if e != nil {
		return mcp.Approval[any]{}, e
	}
	if decision != nil && *decision {
		used, e := r.approvals.Consume(ctx, *pending)
		if e != nil {
			return mcp.Approval[any]{}, e
		}
		s.audit.ApprovalID = pending
		if !used {
			return mcp.Approval[any]{Outcome: r.deny(ctx, &s.audit, "approval already used")}, nil
		}
		return mcp.Approval[any]{Granted: true}, nil
	}
	if decision != nil {
		s.audit.Decision = "denied"
		s.audit.DecisionReason = ptr("human denied the request")
		_, _ = r.log.Insert(ctx, s.audit)
		return mcp.Approval[any]{Outcome: object("decision", "denied", "executed", false, "reason", "human denied the request")}, nil
	}
	s.audit.Decision = "pending_approval"
	s.audit.ApprovalID = pending
	auditCtx := ctx
	if r.ctx.Err() != nil {
		auditCtx = context.WithoutCancel(ctx)
	} // source shutdown returns pending while the request can still finish its audit
	_, _ = r.log.Insert(auditCtx, s.audit)
	return mcp.Approval[any]{Outcome: object("decision", "pending_approval", "executed", false, "approval_id", *pending, "reason", "awaiting human approval — resubmit after it is approved")}, nil
}
func (s *ottoStages) DryRun(ctx context.Context) (any, error) {
	s.audit.Decision = "dry_run"
	s.audit.DryRun = true
	s.audit.OK = true
	_, _ = s.runtime.log.Insert(ctx, s.audit)
	preview := object("tool", s.tool, "arguments", func() any {
		raw := redactedToolJSON(s.short, s.arguments)
		v, _ := orderedjson.Decode([]byte(raw))
		return v
	}(), "note", "dry-run: the tool was NOT executed")
	return object("decision", "dry_run", "executed", false, "dry_run", true, "preview", preview), nil
}
func (s *ottoStages) Audit(ctx context.Context, decision mcp.Decision) (string, error) {
	s.audit.Decision = string(decision)
	return s.runtime.log.Insert(ctx, s.audit)
}

// Subscribe before reading status, re-read only relevant changes/lag or the
// five-second fallback. Shutdown reports the source pending answer; caller
// cancellation aborts and joins the waiter instead.
func (r *Runtime) waitForDecision(ctx context.Context, id string, seconds *uint64) (*bool, error) {
	budget := uint64(0)
	if seconds != nil {
		budget = min(*seconds, 30)
	}
	clock := r.options.ApprovalWaitClock
	until := clock.Now().Add(time.Duration(budget) * time.Second)
	subscription := r.options.Events.Subscribe()
	defer subscription.Close()
	for {
		if row, e := r.approvals.Get(ctx, id); e == nil {
			switch row.Status {
			case "approved", "consumed":
				return ptr(true), nil
			case "denied", "expired", "cancelled":
				return ptr(false), nil
			}
		}
		if !clock.Now().Before(until) || r.ctx.Err() != nil {
			return nil, nil
		}
		tick := min(until.Sub(clock.Now()), 5*time.Second)
		wait, cancel := clock.WithTimeout(ctx, tick)
		for {
			event, e := subscription.Recv(wait)
			if e != nil {
				var lagged *events.LaggedError
				if errors.As(e, &lagged) {
					break
				}
				if errors.Is(e, events.ErrClosed) {
					// Reuse the active receive deadline even when the event bus closes.
					// Clock time is local to this approval wait; parent cancellation is real.
					deadline, _ := wait.Deadline()
					_ = clock.Sleep(ctx, max(deadline.Sub(clock.Now()), 0))
				}
				break
			}
			if changed, ok := event.(events.McpApprovalChanged); ok && (changed.ApprovalID == nil || *changed.ApprovalID == id) {
				break
			}
		}
		cancel()
		if ctx.Err() != nil {
			if r.ctx.Err() != nil {
				return nil, nil
			}
			return nil, ctx.Err()
		}
	}
}
func (r *Runtime) askHuman(ctx context.Context, credential auth.Context, args any) (any, error) {
	title, e := outward.ArgString(args, "title")
	if e != nil {
		return nil, e
	}
	expires, _ := chronotime.FromTime(time.Now().Add(24 * time.Hour))
	expiry := expires.RFC3339()
	approval, e := r.approvals.Create(ctx, mcp.NewApproval{WorkspaceID: stringField(args, "workspace_id"), Kind: "human_ask", ServerName: ptr("otto"), Tool: ptr("otto.ask_human_approval"), Title: title, Detail: stringField(args, "detail"), ArgsRedactedJSON: redactedJSON(args), RequestedBy: ptr(credential.EffectiveUser.ID), RequestedByKind: ptr("mcp_server"), ExpiresAt: &expiry})
	if e != nil {
		return nil, e
	}
	decided, e := r.waitForDecision(ctx, approval.ID, outward.U64Lenient(field(args, "wait_seconds")))
	if e != nil {
		return nil, e
	}
	status := "pending"
	if decided != nil {
		status = "denied"
		if *decided {
			status = "approved"
		}
	}
	return object("approval_id", approval.ID, "status", status, "note", "poll the MCP approvals queue, or pass wait_seconds (≤30) to block briefly"), nil
}
