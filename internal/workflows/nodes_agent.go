package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/skillinline"
	"otto/internal/workspaces"
	"strings"
	"time"
)

// AgentHost borrows the application's actual managed turn service and its session
// host. The composition root supplies one manager/registry/turns combination.
// Workflows closes its calls before these shared dependencies may be closed.
type AgentHost struct {
	Turns     *agentrun.Service
	Manager   *sessionmanager.Manager
	Providers *meta.Registry
	Skills    *skillinline.Resolver
	Home      string
}

func (h *AgentHost) validate() error {
	if h.Turns == nil || h.Manager == nil || h.Providers == nil || h.Skills == nil || h.Home == "" {
		return fmt.Errorf("workflow agent host requires actual turns, manager, providers, skill resolver and captured home")
	}
	return nil
}

type agentScopeKey struct{}

// The driver lends its current node state while blocked in an owned turn call.
// The owned runner joins callbacks on every exit, so the driver cannot resume
// and mutate this state while an OnReady/OnPhase callback still uses it.
type agentNodeScope struct {
	run        *WorkflowRun
	index      int
	iteration  *uint64
	innerIndex *int
}

func agentStopWanted(n Node) bool {
	var keep bool
	_ = json.Unmarshal(bindingFields(n.Params)["keep_session"], &keep)
	return n.Kind != "review_run" && !keep
}
func (s *Service) stopAgentSession(ctx context.Context, sid, runID string) []string {
	h := s.o.Agents
	row, e := h.Manager.Get(ctx, sid)
	if e != nil {
		var problem core.Error
		if errors.As(e, &problem) && problem.Kind == core.NotFound {
			return nil
		}
		return []string{"⚠ could not stop session " + sid + ": " + e.Error()}
	}
	p := bindingFields(row.Meta)
	source, _ := stringSpec(p, "source")
	owner, _ := stringSpec(p, "run_id")
	if source != "workflow" || owner != runID || row.Status == sessionmodel.Exited || row.Status == sessionmodel.Reconnectable {
		return nil
	}
	if h.Providers.SupportsResume(row.Provider) {
		e = h.Manager.Suspend(ctx, sid)
	} else {
		e = h.Manager.KillSession(ctx, sid)
	}
	if e != nil {
		return []string{"⚠ could not stop session " + sid + ": " + e.Error()}
	}
	return nil
}
func (s *Service) agentActor(ctx context.Context, r WorkflowRun, wf Workflow) identity.User {
	s.mu.Lock()
	b := s.budgets[r.ID]
	s.mu.Unlock()
	if b != nil {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.actor != nil {
			return *b.actor
		}
	}
	return s.runActor(ctx, r.ID, wf.CreatedBy)
}
func (s *Service) executeAgentPrompt(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles, step int) (json.RawMessage, []string, error) {
	h := s.o.Agents
	if h == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: " + node.Kind + " (actual managed agent host unavailable)")
	}
	r, e := s.o.Store.GetRun(ctx, runID)
	if e != nil {
		return nil, nil, e
	}
	wf, e := s.o.Store.DefinitionForRun(ctx, r)
	if e != nil {
		return nil, nil, e
	}
	ws, e := s.o.Workspaces.Get(ctx, r.WorkspaceID)
	if e != nil {
		return nil, nil, e
	}
	provider := s.nodeDefaultProvider(ctx, runID, ws)
	runCWD := ws.RootPath
	if cwd, ok := stringSpec(bindingFields(s.runInput(runID, wf, r)), "working_directory"); ok && strings.TrimSpace(cwd) != "" {
		runCWD = expandAgentTilde(cwd, h.Home)
	}
	stall, _ := settings.New(s.o.Store.db).Get(ctx, "wf_step_stall_secs")
	scope, _ := ctx.Value(agentScopeKey{}).(*agentNodeScope)
	var iteration *uint64
	var inner *int
	if scope != nil {
		iteration = scope.iteration
		inner = scope.innerIndex
	}
	spec, e := BuildAgentTurn(AgentTurnInput{WorkflowName: wf.Name, RunID: runID, Node: node, Input: input, RunCWD: runCWD, Home: h.Home, DefaultProvider: provider, Files: files, Step: step, Iteration: iteration, InnerIndex: inner, StuckAfter: AgentStallDuration(stall), Skills: h.Skills})
	if e != nil {
		return nil, nil, e
	}
	var steering *steeringClaim
	if scope != nil && scope.run != nil && scope.index >= 0 && scope.index < len(scope.run.Nodes) {
		steering = s.claimSteering(runID)
		if steering != nil {
			defer steering.close()
			spec.Request.Prompt += steering.section()
		}
	}
	result, logs, e := s.runNodeAgent(ctx, r, wf, ws, node, spec)
	if e != nil {
		return nil, logs, e
	}
	if steering != nil {
		if err := steering.acknowledge(ctx, s.o.Store, runID); err == nil {
			steering.record(&scope.run.Nodes[scope.index])
		} else {
			logs = append(logs, "⚠ could not acknowledge steering notes")
		}
	}
	if agentStopWanted(node) {
		logs = append(logs, s.stopAgentSession(context.WithoutCancel(ctx), result.SessionID, runID)...)
	}
	return agentOutput(result.Reply, result.SessionID, spec.Request.CWD, input), logs, nil
}

// runNodeAgent is shared by source agent-backed nodes. The concrete node builds
// its prompt first; PR drafts omit DoneFile and complete from the actual turn.
// Session teardown remains with the node/scheduler after its whole operation.
func (s *Service) runNodeAgent(ctx context.Context, r WorkflowRun, wf Workflow, ws workspaces.Workspace, node Node, spec AgentTurnSpec) (agentrun.TurnResult, []string, error) {
	h := s.o.Agents
	if h == nil {
		return agentrun.TurnResult{}, nil, invalid("actual managed agent host unavailable")
	}
	scope, _ := ctx.Value(agentScopeKey{}).(*agentNodeScope)
	if spec.Options.DoneFile != nil {
		_ = os.Remove(*spec.Options.DoneFile)
	}
	logs := []string{}
	var live *NodeRunState
	var base []string
	if scope != nil && scope.run != nil && scope.index >= 0 && scope.index < len(scope.run.Nodes) {
		live = &scope.run.Nodes[scope.index]
		base = append([]string(nil), live.Logs...)
		defer func() { live.Logs = base }()
	}
	publish := func() {
		if live != nil {
			_ = s.publish(ctx, scope.run, live)
		}
	}
	appendLogs := func(lines ...string) {
		logs = append(logs, lines...)
		if live != nil {
			live.Logs = agentrun.CapNodeLogs(append(append([]string(nil), base...), logs...), 200)
		}
		publish()
	}
	appendLogs("⏳ starting " + spec.Request.Provider + " session")
	sid := ""
	var probe *agentStepProbe
	spec.Request.OnReady = func(id string) {
		sid = id
		if live != nil {
			found := false
			for _, v := range live.Sessions {
				if v == id {
					found = true
					break
				}
			}
			if !found {
				live.Sessions = append(live.Sessions, id)
			}
			publish()
		}
	}
	feed := newAgentPhaseFeed(spec.Request.Provider)
	spec.Options.OnPhase = func(p agentrun.Phase) {
		lines, a := feed.onPhase(p, time.Now(), func() *agentStepSnapshot {
			if sid == "" {
				return nil
			}
			row, e := h.Manager.Get(ctx, sid)
			if e != nil || row.Provider != "claude" || row.ProviderSessionID == nil {
				return nil
			}
			if probe == nil || probe.sid != sid || probe.psid != *row.ProviderSessionID {
				probe = newAgentStepProbe(sid, row.CWD, *row.ProviderSessionID, h.Home)
			}
			return probe.poll()
		})
		if live != nil && a != nil {
			live.Activity = a
		}
		if len(lines) > 0 {
			appendLogs(lines...)
		} else if a != nil {
			publish()
		}
	}
	var completion *agentrun.CompleteVia
	spec.Options.OnComplete = func(v agentrun.CompleteVia) { completion = &v }
	if attempt, _ := ctx.Value(skipStepKey{}).(*skipStep); attempt != nil {
		spec.Options.OwnedCancelCause = errSkipStep
		spec.Request.OnRetirement = func(original *sessionmanager.SessionRetirement) {
			attempt.sessions = append(attempt.sessions, original)
		}
	}
	result, e := h.Turns.RunOwnedSessionTurnWith(ctx, ws, s.agentActor(ctx, r, wf), spec.Request, spec.Options)
	if e != nil {
		return result, logs, e
	}
	if completion != nil && (spec.Options.DoneFile != nil || *completion != agentrun.IdleTurnNoHandoff) {
		appendLogs(feed.completionLine(*completion))
	}
	return result, logs, nil
}
func agentOutput(reply, sid, cwd string, input json.RawMessage) json.RawMessage {
	out := objectValue(encodeRaw(map[string]any{"reply": reply, "session_id": sid, "working_directory": cwd}))
	for _, key := range []string{"repo_id", "base", "repos", "worktree", "pr", "pr_branch"} {
		if v, ok := bindingFields(input)[key]; ok && string(v) != "null" {
			decoded, _ := orderedjson.Decode(v)
			out.Set(key, decoded)
		}
	}
	return encodeRaw(out)
}
