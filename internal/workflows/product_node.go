package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/product"
	"otto/internal/productrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/textutil"
	"strings"
)

// WorkflowProductHost borrows the actual story context and version authority.
// The owned Workflow NodeAgent turn, not Product Runtime jobs, drives these nodes.
type WorkflowProductHost struct {
	Service    *product.Service
	Repository *productrepo.Repository
}

func (h *WorkflowProductHost) validate(store *state.Store) error {
	if h == nil || h.Service == nil || h.Repository == nil || !h.Repository.UsesStore(store) || !h.Service.UsesRepository(h.Repository) {
		return fmt.Errorf("workflow product host requires actual context service and same selected story repository")
	}
	return nil
}
func ProductStoryID(params, input json.RawMessage) *string {
	for _, raw := range []json.RawMessage{params, input} {
		if v, ok := stringSpec(bindingFields(raw), "story_id"); ok {
			return &v
		}
	}
	return nil
}
func productNodeKind(kind string) (skill, instruction, persist, output string) {
	switch kind {
	case "product_analyze":
		return "grill", "Analyze this product story: surface scope gaps, ambiguities, non-testable acceptance criteria, unhandled edge cases, and risks. Be specific and evidence-based.", "", "analysis"
	case "product_rewrite":
		return "jira-story-writer", "Rewrite this story so it is clear, valuable, and testable. Reply with the rewritten story in Markdown.", "suggested", "body_md"
	default:
		return "story-task-breakdown", "Break this story into an ordered implementation plan of small, independently-verifiable tasks. Reply in Markdown.", "plan", "plan_md"
	}
}
func BuildProductTurn(in AgentTurnInput, actualContext *string) (AgentTurnSpec, error) {
	if in.Skills == nil {
		return AgentTurnSpec{}, invalid("workflow product skill-inline resolver unavailable")
	}
	skill, instruction, _, _ := productNodeKind(in.Node.Kind)
	contextText := ""
	if actualContext != nil {
		contextText = *actualContext
	} else {
		v, e := orderedjson.Decode(cloneRaw(in.Input))
		if e != nil {
			return AgentTurnSpec{}, invalid(e.Error())
		}
		raw, e := orderedjson.Marshal(v)
		if e != nil {
			return AgentTurnSpec{}, invalid(e.Error())
		}
		contextText = textutil.ClipBytes(string(raw), 6000)
	}
	preamble := ""
	var done *string
	if in.Files != nil {
		preamble = in.Files.PreambleFor(in.Step, displayName(in.Node), in.Iteration, in.InnerIndex)
		done = in.Files.StepMDPath(StepBaseName(in.Step, displayName(in.Node), in.Iteration, in.InnerIndex))
	}
	extra, _ := stringSpec(bindingFields(in.Node.Params), "instruction")
	prompt := preamble + in.Skills.Resolve(skill) + "\n\n# Task\n" + instruction + "\n" + extra + "\n\n# Story context\n" + textutil.ClipBytes(contextText, 8000)
	provider, ok := stringSpec(bindingFields(in.Node.Params), "provider")
	if !ok || strings.TrimSpace(provider) == "" {
		provider = in.DefaultProvider
	}
	return BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: in.WorkflowName, RunID: in.RunID, Provider: provider, Prompt: prompt, CWD: NodeCWD(in.Node, in.Input, in.RunCWD, in.Home), Node: in.Node, DoneFile: done, StuckAfter: in.StuckAfter}), nil
}
func (s *Service) productNodeReply(ctx context.Context, node Node, story *string, sid, reply, actor string) (json.RawMessage, error) {
	_, _, kind, key := productNodeKind(node.Kind)
	out := orderedjson.New()
	out.Set("story_id", story)
	out.Set("session_id", sid)
	out.Set(key, reply)
	var persist bool
	_ = json.Unmarshal(bindingFields(node.Params)["persist"], &persist)
	if persist && kind != "" && story != nil {
		notes := "from workflow node " + node.ID
		version, e := s.o.Product.Repository.AddVersion(ctx, productrepo.NewVersion{StoryID: *story, Kind: kind, Title: "Workflow " + node.Kind, BodyMD: reply, ChangeNotes: &notes, CreatedBy: actor})
		if e != nil {
			return nil, core.Error{Kind: core.Internal, Detail: "the step finished but saving its result as a product version failed: " + e.Error()}
		}
		out.Set("version_id", version.ID)
	}
	return encodeRaw(out), nil
}
func (s *Service) executeProduct(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles, step int) (json.RawMessage, []string, error) {
	h := s.o.Product
	if h == nil || s.o.Agents == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: " + node.Kind + " (actual product and managed agent hosts unavailable)")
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
	story := ProductStoryID(node.Params, input)
	var actual *string
	if story != nil {
		if text, e := h.Service.BuildAgentContext(ctx, *story, nil); e == nil {
			actual = &text
		}
	}
	cwd := ws.RootPath
	if v, ok := stringSpec(bindingFields(s.runInput(runID, wf, r)), "working_directory"); ok && strings.TrimSpace(v) != "" {
		cwd = expandAgentTilde(v, s.o.Agents.Home)
	}
	stall, _ := settings.New(s.o.Store.db).Get(ctx, "wf_step_stall_secs")
	scope, _ := ctx.Value(agentScopeKey{}).(*agentNodeScope)
	var iteration *uint64
	var inner *int
	if scope != nil {
		iteration = scope.iteration
		inner = scope.innerIndex
	}
	spec, e := BuildProductTurn(AgentTurnInput{WorkflowName: wf.Name, RunID: runID, Node: node, Input: input, RunCWD: cwd, Home: s.o.Agents.Home, DefaultProvider: s.nodeDefaultProvider(ctx, runID, ws), Files: files, Step: step, Iteration: iteration, InnerIndex: inner, StuckAfter: AgentStallDuration(stall), Skills: s.o.Agents.Skills}, actual)
	if e != nil {
		return nil, nil, e
	}
	result, logs, e := s.runNodeAgent(ctx, r, wf, ws, node, spec)
	if e != nil {
		return nil, logs, e
	}
	// Source scheduler tears down this session even when post-turn persistence fails.
	out, e := s.productNodeReply(ctx, node, story, result.SessionID, result.Reply, s.agentActor(ctx, r, wf).ID)
	if agentStopWanted(node) {
		logs = append(logs, s.stopAgentSession(context.WithoutCancel(ctx), result.SessionID, runID)...)
	}
	if e != nil {
		return nil, logs, e
	}
	logs = append(logs, node.Kind+": complete")
	return out, logs, nil
}
