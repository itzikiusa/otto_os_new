package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/mcp/valuejson"
	"otto/internal/redact"
	"otto/internal/settings"
	"otto/internal/telemetry"
	"reflect"
	"time"
)

type PolicyRepository interface {
	ListApplicable(context.Context, string) ([]PolicyRule, error)
}
type AllowlistRepository interface {
	Resolve(context.Context, string, string, string) (*string, error)
}
type CallLogRepository interface {
	Insert(context.Context, NewCallLog) (string, error)
	Finalize(context.Context, string, bool, *string, *int64, *int64, *int64) error
	FinalizeDecision(context.Context, string, string, string) error
}
type approvalRepository interface {
	ApprovalExpirer
	Get(context.Context, string) (ApprovalRow, error)
	Create(context.Context, NewApproval) (ApprovalRow, error)
	FindUsable(context.Context, ApprovalBinding) (*string, error)
	Consume(context.Context, string) (bool, error)
}
type InvokeContext struct {
	WorkspaceID           *string
	DryRun                bool
	CallerUserID          *string
	CallerKind, Direction string
}

// InvokeOutcome includes the source outcome_to_resp projection. Executed
// approved calls still return decision=allowed; their audit row says approved.
type InvokeOutcome struct {
	Decision   string  `json:"decision"`
	Executed   bool    `json:"executed"`
	DryRun     bool    `json:"dry_run"`
	Reason     *string `json:"reason,omitempty"`
	ApprovalID *string `json:"approval_id,omitempty"`
	Content    any     `json:"content,omitempty"`
	IsError    bool    `json:"-"`
	Preview    any     `json:"preview,omitempty"`
}

func (o InvokeOutcome) MarshalJSON() ([]byte, error) {
	value := map[string]any{"decision": o.Decision, "executed": o.Executed, "dry_run": o.DryRun}
	if o.Reason != nil {
		value["reason"] = *o.Reason
	}
	if o.ApprovalID != nil {
		value["approval_id"] = *o.ApprovalID
	}
	if o.Executed {
		value["content"] = o.Content
		value["is_error"] = o.IsError
	}
	if o.Preview != nil {
		value["preview"] = o.Preview
	}
	return valuejson.Marshal(value)
}
func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
func pointer[T any](value T) *T { return &value }
func (s *Service) requireDangerous(ctx context.Context) bool {
	raw, err := settings.New(s.options.Store).GetCached(ctx, "mcp_require_approval_dangerous", 2*time.Second)
	if err != nil {
		return true
	}
	var value *bool
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return true
	}
	return *value
}

// checkInvokeWorkspace binds a shared call to its current destination and
// membership. Home calls keep the existing authority path.
func (s *Service) checkInvokeWorkspace(ctx context.Context, server ServerDetail, inv InvokeContext, policy access.AccessPolicy) error {
	workspace := invokeWorkspace(server, inv)
	if workspace == server.WorkspaceID {
		return nil
	}
	mismatch := core.Error{Kind: core.Forbidden, Detail: "this MCP server is not available in that workspace"}
	registry, ok := s.options.Registry.(interface {
		IsAvailable(context.Context, string, string) (bool, error)
	})
	if !ok {
		return mismatch
	}
	available, err := registry.IsAvailable(ctx, server.ID, workspace)
	if err != nil {
		return err
	}
	if !available {
		return mismatch
	}
	if inv.CallerUserID == nil {
		return core.Error{Kind: core.Forbidden, Detail: "MCP workspace invocation requires a caller"}
	}
	user, err := identity.New(s.options.Store).Get(ctx, *inv.CallerUserID)
	if err != nil {
		return err
	}
	role, capability := auth.Viewer, access.View
	if policy.Mode == access.Legacy {
		role, capability = auth.Editor, access.Edit
	}
	if err := access.NewRoleChecker(s.options.Store).Check(ctx, user, workspace, role); err != nil {
		return err
	}
	return access.NewGrantsRepo(s.options.Store).CheckGlobal(ctx, user, access.Mcp, capability, "MCP workspace access denied")
}

func invokeWorkspace(server ServerDetail, inv InvokeContext) string {
	if inv.WorkspaceID != nil {
		return *inv.WorkspaceID
	}
	return server.WorkspaceID
}

func (s *Service) Invoke(parent context.Context, id, toolName string, args any, inv InvokeContext) (InvokeOutcome, error) {
	ctx, done, err := s.admitProvider(parent)
	if err != nil {
		return InvokeOutcome{}, err
	}
	defer done()
	approvals, ok := s.options.Approvals.(approvalRepository)
	if s.options.Store == nil || s.options.Policies == nil || s.options.Allowlist == nil || s.options.CallLog == nil || !ok {
		return InvokeOutcome{}, core.Error{Kind: core.Internal, Detail: "MCP governed invocation requires concrete authority and governance repositories"}
	}
	server, err := s.options.Registry.Get(ctx, id)
	if err != nil {
		return InvokeOutcome{}, err
	}
	tool, toolErr := s.options.Tools.GetByName(ctx, id, toolName)
	if toolErr != nil {
		tool = Tool{RiskLabel: "dangerous", InjectionRisk: "high", Mutating: true, Enabled: false, RequireApproval: true}
	}
	stage := &serverStages{service: s, server: server, tool: tool, toolName: toolName, args: args, inv: inv, approvals: approvals}
	policy, err := access.NewResourceAccessRepo(s.options.Store).GetLivePolicy(ctx, access.MCPServer, id)
	if err != nil {
		return InvokeOutcome{}, err
	}
	if err := s.checkInvokeWorkspace(ctx, server, inv, policy); err != nil {
		return InvokeOutcome{}, err
	}
	if policy.Mode == access.Enforced {
		permitted := false
		if inv.CallerUserID != nil {
			user, userErr := identity.New(s.options.Store).Get(ctx, *inv.CallerUserID)
			if userErr == nil {
				verdicts, checkErr := NewResourceAuthorizer(s.options.Store, s.options.Tools).AllowedInWorkspace(ctx, &CallerAccess{}, policy, server, user,
					invokeWorkspace(server, inv), []ResourceCheck{{Operation: "invoke", Child: &toolName}})
				if checkErr != nil {
					return InvokeOutcome{}, checkErr
				}
				permitted = verdicts[0]
			} else {
				var domain core.Error
				if !errors.As(userErr, &domain) || domain.Kind != core.NotFound {
					return InvokeOutcome{}, userErr
				}
			}
		}
		if !permitted {
			return stage.Deny(ctx, "resource access denied")
		}
	}
	if !server.Enabled || (!server.Managed && policy.Mode == access.Legacy) {
		return stage.Deny(ctx, "server is disabled or not managed")
	}
	if inv.WorkspaceID != nil {
		mode, err := s.options.Allowlist.Resolve(ctx, *inv.WorkspaceID, id, toolName)
		if err != nil {
			return InvokeOutcome{}, err
		}
		if mode != nil && *mode == "deny" {
			return stage.Deny(ctx, "workspace allowlist denies this tool")
		}
		if mode == nil && server.DefaultToolAccess == "deny" {
			return stage.Deny(ctx, "not in workspace allowlist (server default = deny)")
		}
	}
	if !tool.Enabled {
		return stage.Deny(ctx, "tool is disabled (per-tool permission)")
	}
	stage.argsHash, err = CanonicalHash(args)
	if err != nil {
		return InvokeOutcome{}, err
	}
	verdict, err := RunGovernance[InvokeOutcome, string](ctx, RegisteredServers, stage, inv.DryRun)
	if err != nil {
		return InvokeOutcome{}, err
	}
	if !verdict.Execute {
		return verdict.Outcome, nil
	}
	armed := true
	defer func() {
		if armed {
			failure := "call aborted before completion"
			_ = s.options.CallLog.Finalize(context.Background(), verdict.Row, false, &failure, nil, nil, nil)
		}
	}()
	lease, err := s.clients.Checkout(server)
	if err != nil {
		return InvokeOutcome{}, err
	}
	defer lease.Release()
	var finish func(string)
	if server.Transport == "sse" {
		finish = telemetry.StartClientSpan(ctx, "mcp.sse.invoke")
	}
	start := time.Now()
	call, callErr := lease.Client().CallToolChecked(ctx, toolName, args, func(checkCtx context.Context) error {
		if err := s.checkBeforeSend(checkCtx, server, toolName, inv, stage.approvalUsed != nil); err != nil {
			return errors.New(redact.RedactText(err.Error()).Value)
		}
		return nil
	})
	var checked *CheckedCallError
	denied := errors.As(callErr, &checked) && checked.Denied
	if finish != nil && !denied {
		switch {
		case ctx.Err() != nil:
			finish("cancelled")
		case callErr != nil || call.IsError:
			finish("error")
		default:
			finish("ok")
		}
	}
	if ctx.Err() != nil {
		return InvokeOutcome{}, ctx.Err()
	}
	if denied {
		armed = false
		reason := checked.Error()
		if err = s.options.CallLog.FinalizeDecision(ctx, verdict.Row, "denied", reason); err != nil {
			return InvokeOutcome{}, err
		}
		return InvokeOutcome{Decision: "denied", Reason: &reason}, nil
	}
	latency := time.Since(start).Milliseconds()
	_ = s.recordHealth(ctx, server, callErr, nil)
	if callErr == nil {
		capped, rows := CapRows(call.Content)
		content := redact.RedactJSON(capped).Value
		size, rowCount := int64(call.Bytes), int64(rows)
		armed = false
		if err = s.options.CallLog.Finalize(ctx, verdict.Row, !call.IsError, nil, &latency, &size, &rowCount); err != nil {
			return InvokeOutcome{}, err
		}
		return InvokeOutcome{Decision: "allowed", Executed: true, Content: content, IsError: call.IsError}, nil
	}
	failure := redact.RedactText(callErr.Error()).Value
	armed = false
	if err = s.options.CallLog.Finalize(ctx, verdict.Row, false, &failure, &latency, nil, nil); err != nil {
		return InvokeOutcome{}, err
	}
	return InvokeOutcome{Decision: "allowed", Executed: true, Content: map[string]any{"error": failure}, IsError: true}, nil
}

type serverStages struct {
	service      *Service
	server       ServerDetail
	tool         Tool
	toolName     string
	args         any
	inv          InvokeContext
	approvals    approvalRepository
	argsHash     string
	approvalUsed *string
}

func (g *serverStages) Policy(ctx context.Context) (PolicyEffect, error) {
	rules, err := g.service.options.Policies.ListApplicable(ctx, stringValue(g.inv.WorkspaceID))
	if err != nil {
		return PolicyEffect{}, err
	}
	return EvaluatePolicy(rules, PolicyContext{ServerID: g.server.ID, ServerName: g.server.Name, Tool: g.toolName, RiskLabel: g.tool.RiskLabel, InjectionRisk: g.tool.InjectionRisk, Mutating: g.tool.Mutating, Direction: g.inv.Direction, CallerKind: g.inv.CallerKind, WorkspaceID: g.inv.WorkspaceID}), nil
}
func (g *serverStages) Deny(ctx context.Context, reason string) (InvokeOutcome, error) {
	_, err := g.audit(ctx, "denied", &reason, false)
	return InvokeOutcome{Decision: "denied", Reason: &reason}, err
}
func (g *serverStages) ApprovalGate(ctx context.Context, policyRequires bool) ApprovalGate {
	return ApprovalGate{Needed: policyRequires || g.tool.RequireApproval || (g.tool.RiskLabel == "dangerous" && g.service.requireDangerous(ctx))}
}
func (g *serverStages) AutoApprove(context.Context) bool { return false }
func (g *serverStages) Approval(ctx context.Context) (Approval[InvokeOutcome], error) {
	id, err := g.approvals.FindUsable(ctx, ApprovalBinding{WorkspaceID: g.inv.WorkspaceID, ServerID: &g.server.ID, Tool: g.toolName, ArgsHash: g.argsHash, RequestedBy: g.inv.CallerUserID})
	if err != nil {
		return Approval[InvokeOutcome]{}, err
	}
	if id != nil {
		row, err := g.approvals.Get(ctx, *id)
		if err != nil {
			return Approval[InvokeOutcome]{}, err
		}
		if !reflect.DeepEqual(row.RequestedBy, g.inv.CallerUserID) {
			out, err := g.Deny(ctx, "approval belongs to another caller")
			return Approval[InvokeOutcome]{Outcome: out}, err
		}
		consumed, err := g.approvals.Consume(ctx, *id)
		if err != nil {
			return Approval[InvokeOutcome]{}, err
		}
		if !consumed {
			out, err := g.Deny(ctx, "approval was already used")
			return Approval[InvokeOutcome]{Outcome: out}, err
		}
		g.approvalUsed = id
		return Approval[InvokeOutcome]{Granted: true}, nil
	}
	redacted, err := valuejson.Marshal(redact.RedactJSON(g.args).Value)
	if err != nil {
		return Approval[InvokeOutcome]{}, err
	}
	expires, err := chronotime.FromTime(time.Now().Add(120 * time.Minute))
	if err != nil {
		return Approval[InvokeOutcome]{}, err
	}
	title := g.server.Name + " → " + g.toolName
	row, err := g.approvals.Create(ctx, NewApproval{WorkspaceID: g.inv.WorkspaceID, Kind: "tool_call", ServerID: &g.server.ID, ServerName: &g.server.Name, Tool: &g.toolName, Title: title, Detail: pointer(fmt.Sprintf("Approve %s MCP tool '%s' on server '%s'.", g.tool.RiskLabel, g.toolName, g.server.Name)), ArgsRedactedJSON: string(redacted), ArgsHash: &g.argsHash, RiskLabel: &g.tool.RiskLabel, RequestedBy: g.inv.CallerUserID, RequestedByKind: &g.inv.CallerKind, ExpiresAt: pointer(expires.RFC3339())})
	if err != nil {
		return Approval[InvokeOutcome]{}, err
	}
	g.approvalUsed = &row.ID
	_, err = g.audit(ctx, "pending_approval", pointer("awaiting approval for "+g.tool.RiskLabel+" tool"), false)
	return Approval[InvokeOutcome]{Outcome: InvokeOutcome{Decision: "pending_approval", ApprovalID: &row.ID, Reason: pointer("awaiting human approval: " + title)}}, err
}
func (g *serverStages) DryRun(ctx context.Context) (InvokeOutcome, error) {
	preview := map[string]any{"executed": false, "mode": "preview", "would_call": map[string]any{"server": g.server.Name, "tool": g.toolName, "arguments": redact.RedactJSON(g.args).Value}, "note": "dry-run: arguments validated and target resolved; the tool was NOT executed"}
	_, err := g.audit(ctx, "dry_run", nil, true)
	return InvokeOutcome{Decision: "dry_run", DryRun: true, Preview: preview}, err
}
func (g *serverStages) Audit(ctx context.Context, decision Decision) (string, error) {
	return g.audit(ctx, string(decision), nil, false)
}
func (g *serverStages) audit(ctx context.Context, decision string, reason *string, ok bool) (string, error) {
	raw, err := valuejson.Marshal(redact.RedactJSON(g.args).Value)
	if err != nil {
		return "", err
	}
	return g.service.options.CallLog.Insert(ctx, NewCallLog{WorkspaceID: g.inv.WorkspaceID, ServerID: &g.server.ID, ServerName: &g.server.Name, Tool: g.toolName, Direction: g.inv.Direction, CallerUserID: g.inv.CallerUserID, CallerKind: &g.inv.CallerKind, ArgsRedactedJSON: string(raw), Decision: decision, DecisionReason: reason, RiskLabel: &g.tool.RiskLabel, InjectionRisk: &g.tool.InjectionRisk, DryRun: decision == "dry_run", OK: ok, ApprovalID: g.approvalUsed})
}

func (s *Service) checkBeforeSend(ctx context.Context, original ServerDetail, toolName string, inv InvokeContext, approved bool) error {
	deny := func(reason string) error { return core.Error{Kind: core.Conflict, Detail: reason} }
	server, err := s.options.Registry.Get(ctx, original.ID)
	if err != nil {
		return err
	}
	if !server.Enabled {
		return deny("server disabled before execution")
	}
	if server.UpdatedAt != original.UpdatedAt || server.Transport != original.Transport || server.Command != original.Command || !reflect.DeepEqual(server.Args, original.Args) || !reflect.DeepEqual(server.Env, original.Env) || !reflect.DeepEqual(server.Headers, original.Headers) || !reflect.DeepEqual(server.URL, original.URL) {
		return deny("server configuration changed; retry the tool call")
	}
	tool, err := s.options.Tools.GetByName(ctx, server.ID, toolName)
	if err != nil {
		return err
	}
	if !tool.Enabled {
		return deny("tool disabled before execution")
	}
	if inv.WorkspaceID != nil {
		mode, err := s.options.Allowlist.Resolve(ctx, *inv.WorkspaceID, server.ID, toolName)
		if err != nil {
			return err
		}
		if mode != nil && *mode == "deny" || mode == nil && server.DefaultToolAccess == "deny" {
			return deny("workspace access revoked before execution")
		}
	}
	rules, err := s.options.Policies.ListApplicable(ctx, stringValue(inv.WorkspaceID))
	if err != nil {
		return err
	}
	effect := EvaluatePolicy(rules, PolicyContext{ServerID: server.ID, ServerName: server.Name, Tool: toolName, RiskLabel: tool.RiskLabel, InjectionRisk: tool.InjectionRisk, Mutating: tool.Mutating, Direction: inv.Direction, CallerKind: inv.CallerKind, WorkspaceID: inv.WorkspaceID})
	if effect.Kind == "deny" {
		return deny("policy denied: " + effect.Reason)
	}
	if effect.Kind == "require_dry_run" {
		return deny("policy now requires a dry run; retry for a preview")
	}
	if (tool.RequireApproval || effect.Kind == "require_approval" || tool.RiskLabel == "dangerous" && s.requireDangerous(ctx)) && !approved {
		return deny("approval now required; retry to request approval")
	}
	policy, err := access.NewResourceAccessRepo(s.options.Store).GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		return err
	}
	if err := s.checkInvokeWorkspace(ctx, server, inv, policy); err != nil {
		return err
	}
	if policy.Mode == access.Legacy {
		if !server.Managed {
			return deny("server is no longer managed")
		}
		return nil
	}
	if inv.CallerUserID == nil {
		return deny("resource access revoked before execution")
	}
	user, err := identity.New(s.options.Store).Get(ctx, *inv.CallerUserID)
	if err != nil {
		return err
	}
	verdicts, err := NewResourceAuthorizer(s.options.Store, s.options.Tools).AllowedInWorkspace(ctx, &CallerAccess{}, policy, server, user,
		invokeWorkspace(server, inv), []ResourceCheck{{Operation: "invoke", Child: &toolName}})
	if err != nil {
		return err
	}
	if !verdicts[0] {
		return deny("resource access revoked before execution")
	}
	return nil
}

// EvaluatePreview is policy-only and read-only. HTTP callers separately check
// workspace visibility; this helper deliberately performs no health probe,
// approval creation, audit insert, enabled-tool gate or transport work.
func (s *Service) EvaluatePreview(parent context.Context, id, toolName string, workspace *string) (map[string]any, error) {
	ctx, done, err := s.admit(parent)
	if err != nil {
		return nil, err
	}
	defer done()
	if s.options.Policies == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "MCP policy preview requires policy repository"}
	}
	server, err := s.options.Registry.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	tool, err := s.options.Tools.GetByName(ctx, id, toolName)
	if err != nil {
		tool = Tool{RiskLabel: "dangerous", InjectionRisk: "high", Mutating: true}
	}
	rules, err := s.options.Policies.ListApplicable(ctx, stringValue(workspace))
	if err != nil {
		return nil, err
	}
	effect := EvaluatePolicy(rules, PolicyContext{ServerID: server.ID, ServerName: server.Name, Tool: toolName, RiskLabel: tool.RiskLabel, InjectionRisk: tool.InjectionRisk, Mutating: tool.Mutating, Direction: "outbound", CallerKind: "ui", WorkspaceID: workspace})
	var reason any
	if effect.Kind != "allow" {
		reason = effect.Reason
	}
	return map[string]any{"server": server.Name, "tool": toolName, "risk_label": tool.RiskLabel, "injection_risk": tool.InjectionRisk, "policy_decision": effect.Kind, "reason": reason}, nil
}
