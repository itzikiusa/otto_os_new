package ottoserver

import (
	"context"
	"errors"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/caller"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcp/uicommands"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/redact"
	"otto/internal/repodirectory"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/telemetryrequest"
	"otto/internal/workspaces"
	"slices"
	"strings"
	"sync"
	"time"
)

type RepositoryResolver interface {
	Resolve(context.Context, auth.Context, *string, *string) (repodirectory.Resolved, error)
}
type ArtifactReader interface {
	GetArtifact(context.Context, string) (*designhall.DesignArtifact, error)
}
type RuntimeOptions struct {
	Store        *state.Store
	Events       *events.Bus
	Sessions     agentrefs.SessionReader
	AgentPolicy  *agentpolicy.Service
	References   *agentrefs.Service
	UI           *uibridge.RunService
	SelfCalls    *selfcall.Executor
	Repositories RepositoryResolver
	Artifacts    ArtifactReader
	// Optional trusted composition dependency; never a request/config field.
	ApprovalWaitClock ApprovalWaitClock
}

// Runtime borrows its actual repositories and host capabilities. Close cancels
// and joins its active calls; it never closes the host's store/client/cache/bus.
type Runtime struct {
	options    RuntimeOptions
	settings   *settings.SettingsRepo
	approvals  *mcprepo.Approvals
	log        *mcprepo.CallLog
	auto       *mcprepo.AutoApprove
	references *ReferenceResolver
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	closed     bool
	calls      sync.WaitGroup
}

func NewRuntime(parent context.Context, options RuntimeOptions) (*Runtime, error) {
	if parent == nil || options.Store == nil || options.Events == nil || options.Sessions == nil || options.AgentPolicy == nil || options.References == nil || options.UI == nil || options.SelfCalls == nil || options.Repositories == nil || options.Artifacts == nil {
		return nil, errors.New("outward runtime requires actual lifetime, store, events, sessions, agent policy, references, UI, self-call executor, repository and artifact providers")
	}
	if options.ApprovalWaitClock == nil {
		options.ApprovalWaitClock = realApprovalWaitClock{}
	}
	refs, e := NewReferenceResolver(options.References)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &Runtime{options: options, settings: settings.New(options.Store), approvals: mcprepo.NewApprovals(options.Store), log: mcprepo.NewCallLog(options.Store), auto: mcprepo.NewAutoApprove(options.Store), references: refs, ctx: ctx, cancel: cancel}, nil
}
func (r *Runtime) Close() { r.mu.Lock(); r.closed = true; r.cancel(); r.mu.Unlock(); r.calls.Wait() }
func (r *Runtime) admit(parent context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, core.Error{Kind: core.Conflict, Detail: "outward runtime is closed"}
	}
	r.calls.Add(1)
	r.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(r.ctx, cancel)
	if r.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel(); r.calls.Done() }, nil
}
func object(pairs ...any) *orderedjson.Object {
	out := orderedjson.New()
	for i := 0; i < len(pairs); i += 2 {
		out.Set(pairs[i].(string), pairs[i+1])
	}
	return out
}
func ptr[T any](value T) *T { return &value }
func stringField(value any, key string) *string {
	if v, ok := field(value, key).(string); ok {
		return &v
	}
	return nil
}
func nonemptyField(value any, key string) *string {
	v := stringField(value, key)
	if v == nil || *v == "" {
		return nil
	}
	return v
}
func redactedJSON(value any) string {
	raw, _ := orderedjson.Marshal(redact.RedactJSON(value).Value)
	return string(raw)
}
func redactedToolJSON(short string, value any) string {
	if short == "api_upsert_request" {
		value = outward.RedactAPIUpsertIntent(value)
	}
	return redactedJSON(value)
}
func (r *Runtime) setting(ctx context.Context, key string) any {
	raw, e := r.settings.GetCached(ctx, key, 2*time.Second)
	if e != nil || raw == nil {
		return nil
	}
	value, _ := orderedjson.Decode(raw)
	return value
}
func (r *Runtime) settingBool(ctx context.Context, key string, fallback bool) bool {
	if v, ok := r.setting(ctx, key).(bool); ok {
		return v
	}
	return fallback
}
func stringsValue(value any) *[]string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		v, ok := item.(string)
		if !ok {
			return nil
		}
		out = append(out, v)
	}
	return &out
}
func (r *Runtime) enabledTools(ctx context.Context) []string {
	known := stringsValue(r.setting(ctx, "mcp_otto_server_ui_tools_known"))
	var knownValues []string
	if known != nil {
		knownValues = *known
	}
	return outward.MergeEnabled(stringsValue(r.setting(ctx, "mcp_otto_server_tools")), knownValues, uicommands.ToolNames())
}
func (r *Runtime) deny(ctx context.Context, audit *mcp.NewCallLog, reason string) any {
	audit.Decision = "denied"
	audit.DecisionReason = ptr(reason)
	_, _ = r.log.Insert(ctx, *audit)
	return object("decision", "denied", "executed", false, "reason", reason)
}
func (r *Runtime) unresolved(ctx context.Context, audit *mcp.NewCallLog, e error) any {
	message := redact.RedactText(e.Error()).Value
	audit.Decision = "error"
	audit.DecisionReason = ptr("reference did not resolve")
	audit.Error = &message
	_, _ = r.log.Insert(ctx, *audit)
	return object("decision", "error", "executed", false, "is_error", true, "content", object("error", message))
}
func (r *Runtime) refFailure(ctx context.Context, audit *mcp.NewCallLog, e error) any {
	var domain core.Error
	if errors.As(e, &domain) && domain.Kind == core.Forbidden {
		return r.deny(ctx, audit, domain.Detail)
	}
	return r.unresolved(ctx, audit, e)
}

// Invoke ports governed_invoke; only the HTTP legacy wrapper adds ui_granted.
func (r *Runtime) Invoke(parent context.Context, credential auth.Context, tool string, arguments any, dryRun bool, waitSeconds *uint64) (any, error) {
	ctx, done, e := r.admit(parent)
	if e != nil {
		return nil, e
	}
	defer done()
	short := strings.TrimPrefix(tool, "otto.")
	if short == "wait_session" {
		telemetryrequest.Suppress(ctx)
	}
	arguments = orderedjson.Clone(arguments)
	if short == "api_upsert_request" {
		normalized, err := outward.NormalizeAPIUpsertIntent(arguments)
		if err != nil {
			return nil, err
		}
		arguments = normalized
	}
	if filled, e := r.fillVaultWorkspace(ctx, credential, short, arguments); e != nil {
		return nil, e
	} else if filled != nil {
		arguments = filled
	}
	if normalized := outward.NormalizeValueArgs(short, arguments); normalized != nil {
		arguments = normalized
	}
	audit := mcp.NewCallLog{Tool: tool, Direction: "inbound", ServerName: ptr("otto"), CallerUserID: ptr(credential.EffectiveUser.ID), CallerKind: ptr("mcp_server"), ArgsRedactedJSON: redactedToolJSON(short, arguments), CallerSessionID: caller.CallingSession(credential)}
	var session *sessionmodel.Session
	var sessionWS *string
	if audit.CallerSessionID != nil {
		if row, e := r.options.Sessions.Get(ctx, *audit.CallerSessionID); e == nil {
			session = &row
			sessionWS = ptr(row.WorkspaceID)
		}
	}
	audit.WorkspaceID = sessionWS
	if ws := stringField(arguments, "workspace_id"); ws != nil && agentrefs.LooksLikeID(*ws) {
		audit.WorkspaceID = ws
	}
	if credential.MCPScope != nil {
		var workspace *string
		if ws := stringField(arguments, "workspace_id"); ws != nil && agentrefs.LooksLikeID(*ws) {
			workspace = ws
		}
		if reason := credential.MCPScope.DenyReason(short, outward.ToolIsMutating(short), workspace); reason != nil {
			return r.deny(ctx, &audit, "token scope: "+*reason), nil
		}
	}
	enabled := r.settingBool(ctx, "mcp_otto_server_enabled", false)
	isUI := uicommands.IsUITool(short)
	uiSession := isUI && credential.ManagedSessionID != nil
	nativeWriter := credential.ManagedSessionID != nil && outward.NativeSessionWriter(short)
	if !outward.MCPToolEnabledForToken(credential.MCPInternal || nativeWriter, uiSession, enabled, r.enabledTools(ctx), short) {
		reason := "the Otto MCP server is disabled"
		if enabled {
			reason = "this tool is not enabled on the Otto MCP server"
		}
		return r.deny(ctx, &audit, reason), nil
	}
	gate, agent := r.options.AgentPolicy.Evaluate(ctx, credential, short, arguments, session)
	if gate.Kind == agentpolicy.Deny {
		return r.deny(ctx, &audit, gate.Reason), nil
	}
	personOnlyAgent := outward.ToolIsPersonOnly(short) && !caller.IsHuman(credential)
	var forced *forcedApproval
	if gate.Kind == agentpolicy.ForceApproval {
		forced = &forcedApproval{gate.Reason, gate.Risk}
	} else if personOnlyAgent {
		forced = &forcedApproval{"deciding an improvement edit is a person's decision — approve to apply it as yourself", "dangerous"}
	}
	var repoLabel *string
	changed := false
	if filled, label, e := r.fillRepo(ctx, credential, short, arguments); e != nil {
		return r.refFailure(ctx, &audit, e), nil
	} else if filled != nil {
		arguments = filled
		repoLabel = label
		changed = true
	}
	if filled, e := r.references.Fill(ctx, credential, short, arguments, forced != nil); e != nil {
		return r.refFailure(ctx, &audit, e), nil
	} else if filled != nil {
		arguments = filled
		changed = true
	}
	if filled, e := r.fillDesign(ctx, short, arguments); e != nil {
		return r.refFailure(ctx, &audit, e), nil
	} else if filled != nil {
		arguments = filled
		changed = true
	}
	if changed {
		audit.ArgsRedactedJSON = redactedToolJSON(short, arguments)
	}
	if credential.MCPScope != nil {
		if reason := outward.PinVerdict(*credential.MCPScope, short, arguments); reason != nil {
			return r.deny(ctx, &audit, *reason), nil
		}
	}
	hash, e := mcp.CanonicalHash(arguments)
	if e != nil {
		return nil, e
	}
	var workspace *string
	if !outward.PinGlobal(short) && !slices.Contains(outward.PinUnverifiable(), short) {
		workspace = nonemptyField(arguments, "workspace_id")
	}
	switch {
	case workspace != nil:
		audit.WorkspaceID = workspace
	case sessionWS != nil:
		audit.WorkspaceID = sessionWS
	default:
		for _, probe := range outward.PinProbes() {
			if probe.Tool == short {
				audit.WorkspaceID = nil
				break
			}
		}
	}
	stages := &ottoStages{runtime: r, credential: credential, tool: tool, short: short, arguments: arguments, workspace: workspace, hash: hash, audit: audit, repoLabel: repoLabel, forced: forced, agent: agent, waitSeconds: waitSeconds, dangerous: outward.ToolIsDangerous(short), tokenGrant: credential.MCPScope != nil && credential.MCPScope.AllowWrites && r.settingBool(ctx, "mcp_trust_token_write_grant", true)}
	verdict, e := mcp.RunGovernance[any, string](ctx, mcp.OttoTools, stages, dryRun)
	if e != nil {
		return nil, e
	}
	if !verdict.Execute {
		return verdict.Outcome, nil
	}
	auditID := verdict.Row
	armed := true
	defer func() {
		if armed {
			failure := "call aborted before completion"
			_ = r.log.Finalize(context.WithoutCancel(ctx), auditID, false, &failure, nil, nil, nil)
		}
	}()
	bound := (*string)(nil)
	switch short {
	case "room_post", "room_read":
		bound = caller.CallingSession(credential)
	case "assistant_remember", "assistant_forget", "assistant_recall":
		bound = credential.MCPSessionID
	}
	if bound != nil {
		if out := cloneObject(arguments); out != nil {
			out.Set("session_id", *bound)
			arguments = out
		}
	}
	started := time.Now()
	var value any
	var executeError error
	if isUI {
		value, executeError = r.options.UI.Run(ctx, credential, short, arguments)
	} else if kind := directoryKind(short); kind != nil {
		filter := nonemptyField(arguments, "workspace_id")
		current := sessionWS
		if current == nil {
			current = filter
		}
		value, executeError = r.options.References.Directory(ctx, credential, *kind, filter, current)
	} else if personOnlyAgent && verdict.Decision != mcp.Approved {
		executeError = core.Error{Kind: core.Forbidden, Detail: short + " needs a person's approval when an agent calls it"}
	} else if short == "ask_human_approval" {
		value, executeError = r.askHuman(ctx, credential, arguments)
	} else {
		binding := caller.SelfCallBinding(credential)
		if personOnlyAgent && verdict.Decision == mcp.Approved {
			binding = nil
		}
		value, executeError = r.options.SelfCalls.Execute(ctx, credential.EffectiveUser.ID, short, arguments, binding)
	}
	// Source ask_human_approval treats daemon shutdown as an undecided answer.
	// Keep request cancellation distinct: it still drops the executing call.
	humanAskShutdown := short == "ask_human_approval" && executeError == nil && r.ctx.Err() != nil && parent.Err() == nil
	if ctx.Err() != nil && !humanAskShutdown {
		return nil, ctx.Err()
	}
	finalizeCtx := ctx
	if humanAskShutdown {
		finalizeCtx = context.WithoutCancel(ctx)
	}
	latency := time.Since(started).Milliseconds()
	armed = false
	if executeError == nil {
		raw, _ := orderedjson.Marshal(value)
		size := int64(len(raw))
		_ = r.log.Finalize(finalizeCtx, auditID, true, nil, &latency, &size, nil)
		env := object("decision", "allowed", "executed", true, "content", value)
		if !isUI && stages.autoRule != nil {
			env.Set("auto_approved_by", autoEnvelope(*stages.autoRule))
		}
		return env, nil
	}
	var uiError uibridge.UIError
	if isUI && errors.As(executeError, &uiError) {
		message := redact.RedactText(uiError.Message).Value
		failure := uiError.Code + ": " + message
		_ = r.log.Finalize(finalizeCtx, auditID, false, &failure, &latency, nil, nil)
		return uiErrorEnvelope(uiError.Code, message), nil
	}
	message := redact.RedactText(executeError.Error()).Value
	_ = r.log.Finalize(finalizeCtx, auditID, false, &message, &latency, nil, nil)
	env := object("decision", "error", "executed", true, "is_error", true, "content", object("error", message))
	if stages.autoRule != nil {
		env.Set("auto_approved_by", autoEnvelope(*stages.autoRule))
	}
	return env, nil
}
func directoryKind(tool string) *agentrefs.Kind {
	for _, entry := range outward.DirectoryTools() {
		if entry.Tool == tool {
			if kind, ok := agentrefs.KindOf(entry.Kind); ok {
				return &kind
			}
		}
	}
	return nil
}
func uiErrorEnvelope(code, message string) any {
	return object("decision", "error", "executed", !slices.Contains([]string{"pending_grant", "no_ui_client", "invalid_args", "forbidden", "not_found"}, code), "is_error", true, "code", code, "reason", message, "content", object("error", message, "code", code))
}
func autoEnvelope(rule mcp.AutoApproveRule) any {
	return object("id", rule.ID, "name", rule.Name, "scope", rule.Scope, "workspace_id", optionString(rule.WorkspaceID), "session_id", optionString(rule.SessionID), "target_kind", rule.TargetKind, "target", rule.Target)
}
func optionString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
func (r *Runtime) fillVaultWorkspace(ctx context.Context, credential auth.Context, tool string, args any) (any, error) {
	if !strings.HasPrefix(tool, "vault_") || nonemptyField(args, "workspace_id") != nil {
		return nil, nil
	}
	insert := func(workspace string) any {
		out := cloneObject(args)
		if args == nil {
			out = orderedjson.New()
		}
		out.Set("workspace_id", workspace)
		return out
	}
	if pin := scopePin(credential); pin != nil {
		return insert(*pin), nil
	}
	repo := workspaces.New(r.options.Store)
	rows := []outward.WorkspaceMembership{}
	if credential.EffectiveUser.IsRoot {
		values, e := repo.ListUserAll(ctx)
		if e != nil {
			return nil, e
		}
		for _, w := range values {
			rows = append(rows, outward.WorkspaceMembership{ID: w.ID, Role: auth.Admin})
		}
	} else {
		values, e := repo.ListUserForUser(ctx, credential.EffectiveUser.ID)
		if e != nil {
			return nil, e
		}
		for _, w := range values {
			rows = append(rows, outward.WorkspaceMembership{ID: w.ID, Role: auth.Role(w.MyRole.String())})
		}
	}
	workspace := outward.PickVaultWorkspace(rows, outward.ToolIsMutating(tool))
	if workspace == nil {
		return nil, core.Error{Kind: core.Invalid, Detail: "no accessible workspace to scope this vault call — pass 'workspace_id'"}
	}
	return insert(*workspace), nil
}
func (r *Runtime) fillRepo(ctx context.Context, credential auth.Context, tool string, args any) (any, *string, error) {
	workspace := nonemptyField(args, "workspace_id")
	if tool == "list_repos" {
		if pin := scopePin(credential); workspace == nil && pin != nil {
			out := cloneObject(args)
			if args == nil {
				out = orderedjson.New()
			}
			out.Set("workspace_id", *pin)
			return out, nil, nil
		}
		return nil, nil, nil
	}
	if !slices.Contains(outward.RepoRefTools(), tool) {
		return nil, nil, nil
	}
	resolved, e := r.options.Repositories.Resolve(ctx, credential, stringField(args, "repo_id"), workspace)
	if e != nil {
		return nil, nil, e
	}
	out := cloneObject(args)
	if args == nil {
		out = orderedjson.New()
	}
	out.Set("repo_id", resolved.Entry.Repo.ID)
	out.Set("workspace_id", resolved.Entry.Repo.WorkspaceID)
	return out, ptr(resolved.Label()), nil
}
func (r *Runtime) fillDesign(ctx context.Context, tool string, args any) (any, error) {
	if !slices.Contains(outward.DesignWSTools(), tool) || cloneObject(args) == nil {
		return nil, nil
	}
	id := nonemptyField(args, "artifact_id")
	if id == nil {
		return nil, nil
	}
	artifact, e := r.options.Artifacts.GetArtifact(ctx, *id)
	if e != nil || artifact == nil {
		return nil, nil
	}
	out := cloneObject(args)
	out.Set("workspace_id", artifact.WorkspaceID)
	return out, nil
}
