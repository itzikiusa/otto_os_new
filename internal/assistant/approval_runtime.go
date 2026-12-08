package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"otto/internal/assistantrepo"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/serdejson"
)

const MaxApprovalWaitSeconds uint64 = 30

type ApprovalResponse struct {
	Task     assistantrepo.Task `json:"task"`
	Decision string             `json:"decision"`
	Reason   json.RawMessage    `json:"reason"`
}
type SettledApproval struct {
	Decision    string  `json:"decision"`
	Reason      *string `json:"reason"`
	DecidedAt   *string `json:"decided_at"`
	Via         string  `json:"via"`
	AlwaysAllow *string `json:"always_allow,omitempty"`
}

func ApprovalDecision(state string, result json.RawMessage) string {
	if state == "needs_you" {
		return "pending"
	}
	value, e := orderedjson.Decode(result)
	if e == nil {
		if obj, ok := value.(*orderedjson.Object); ok {
			via, _ := obj.Get("via")
			decision, _ := obj.Get("decision")
			if via == "mcp_approvals" && decision == "approved" {
				return "approved"
			}
		}
	}
	return "denied"
}
func approvalTitle(card ApprovalCard) string { return takeChars(card.What+" → "+card.Where, 200) }
func (s *Tasks) canonicalDecision(ctx context.Context, id string, approved bool, owner string, reason *string) (mcp.ApprovalRow, bool, error) {
	approvals := mcprepo.NewApprovals(s.threads.o.Store)
	row, e := approvals.Decide(ctx, id, approved, owner, reason)
	if e == nil {
		return row, true, nil
	}
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Conflict {
		return mcp.ApprovalRow{}, false, e
	}
	row, e = approvals.Get(ctx, id)
	if e != nil {
		return mcp.ApprovalRow{}, false, e
	}
	switch row.Status {
	case "approved", "denied", "expired":
		return row, false, nil
	}
	return mcp.ApprovalRow{}, false, core.Error{Kind: core.Conflict, Detail: "approval is " + row.Status}
}

// SettleApproval installs a destination grant only after winning the canonical
// repository pending decision. Replayed or losing requests mirror that row.
func (s *Tasks) SettleApproval(ctx context.Context, id string, approved bool, owner string, reason, grant *string) (SettledApproval, error) {
	row, won, e := s.canonicalDecision(ctx, id, approved, owner, reason)
	if e != nil {
		return SettledApproval{}, e
	}
	result := SettledApproval{Decision: row.Status, Reason: row.DecisionNote, DecidedAt: row.DecidedAt, Via: "mcp_approvals"}
	if grant != nil && won && row.Status == "approved" {
		principal, e := s.threads.repo.AssistantPrincipal(ctx, owner)
		if e != nil {
			return SettledApproval{}, e
		}
		if e = s.threads.repo.SetGrant(ctx, principal, "tool_destination", *grant, "allow"); e != nil {
			return SettledApproval{}, e
		}
		result.AlwaysAllow = cloneString(grant)
	}
	return result, nil
}
func (s *Tasks) RequestApproval(ctx context.Context, owner string, thread *string, args json.RawMessage) (ApprovalResponse, error) {
	card, e := ApprovalCardFrom(args)
	if e != nil {
		return ApprovalResponse{}, core.Error{Kind: core.Invalid, Detail: e.Error()}
	}
	value, e := orderedjson.Decode(args)
	if e != nil {
		return ApprovalResponse{}, e
	}
	var wait uint64
	if obj, ok := value.(*orderedjson.Object); ok {
		if v, ok := obj.Get("wait_seconds"); ok {
			raw, e := orderedjson.Marshal(v)
			if e == nil {
				field := serdejson.Field{Kind: serdejson.Uint64}
				if _, e := serdejson.ParseField(raw, field); e == nil {
					_ = json.Unmarshal(raw, &wait)
				}
			}
		}
	}
	wait = min(wait, MaxApprovalWaitSeconds)
	if card.AlwaysAllowAllowed {
		if resource := AlwaysAllowResource(card); resource != nil {
			principal, e := s.threads.repo.AssistantPrincipal(ctx, owner)
			if e != nil {
				return ApprovalResponse{}, e
			}
			mode, e := s.threads.repo.GrantMode(ctx, principal, "tool_destination", *resource)
			if e != nil {
				return ApprovalResponse{}, e
			}
			if mode != nil && *mode == "allow" {
				task, e := s.threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: cloneString(thread), Kind: "approval", State: "done", Title: approvalTitle(card), Detail: card.What, Origin: "thread"})
				if e != nil {
					return ApprovalResponse{}, e
				}
				task, e = s.threads.repo.SetTaskState(ctx, task.ID, "done", nil, wire(map[string]any{"decision": "approved", "always_allow": true, "card": card}))
				if e != nil {
					return ApprovalResponse{}, e
				}
				s.emitTaskOnly(task)
				if thread != nil {
					s.threads.systemTurn(ctx, owner, *thread, "approval", "Allowed (always allow): "+approvalTitle(card), wire(map[string]any{"task_id": task.ID}))
				}
				return ApprovalResponse{Task: task, Decision: "approved", Reason: wire("always allow")}, nil
			}
		}
	}
	expiry, e := chronotime.Now().CheckedAdd(chronotime.DeltaFromDuration(24 * time.Hour))
	if e != nil {
		return ApprovalResponse{}, e
	}
	expiryText := expiry.RFC3339()
	server := "otto"
	tool := card.Category
	if card.Tool != nil {
		tool = *card.Tool
	}
	tool = "assistant:" + tool
	detail := string(wire(card))
	requestKind := "agent"
	redacted, e := orderedjson.Marshal(redact.RedactJSON(value).Value)
	if e != nil {
		return ApprovalResponse{}, e
	}
	canonical, e := mcprepo.NewApprovals(s.threads.o.Store).Create(ctx, mcp.NewApproval{Kind: "assistant_outward", ServerName: &server, Tool: &tool, Title: approvalTitle(card), Detail: &detail, ArgsRedactedJSON: string(redacted), RiskLabel: &card.Category, RequestedBy: &owner, RequestedByKind: &requestKind, ExpiresAt: &expiryText})
	if e != nil {
		return ApprovalResponse{}, e
	}
	task, e := s.threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: cloneString(thread), Kind: "approval", State: "needs_you", Title: approvalTitle(card), Detail: card.What, Origin: "thread", NeedsYou: wire(map[string]any{"kind": "approval", "prompt": "Otto wants to " + card.Category + " — " + approvalTitle(card), "approval": card, "mcp_approval_id": canonical.ID})})
	if e != nil {
		return ApprovalResponse{}, e
	}
	s.emitTaskOnly(task)
	s.emitNeeds(ctx, task)
	if thread != nil {
		s.threads.systemTurn(ctx, owner, *thread, "approval", "Waiting for your approval: "+approvalTitle(card), wire(map[string]any{"task_id": task.ID}))
	}
	for waited := uint64(0); waited < wait && task.State == "needs_you"; waited++ {
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ApprovalResponse{}, ctx.Err()
		case <-timer.C:
		}
		task, e = s.threads.repo.GetTaskAny(ctx, task.ID)
		if e != nil {
			return ApprovalResponse{}, e
		}
	}
	reason := json.RawMessage("null")
	var result map[string]json.RawMessage
	if json.Unmarshal(task.Result, &result) == nil {
		if raw, ok := result["reason"]; ok {
			reason = raw
		}
	}
	return ApprovalResponse{Task: task, Decision: ApprovalDecision(task.State, task.Result), Reason: reason}, nil
}
