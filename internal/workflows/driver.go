package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/agentrun"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"strings"
	"time"
)

func displayName(n Node) string {
	if strings.TrimSpace(n.Name) != "" {
		return n.Name
	}
	return n.Kind
}
func objectValue(raw json.RawMessage) *orderedjson.Object {
	if len(raw) > 0 {
		v, e := orderedjson.Decode(raw)
		if e == nil {
			if o, ok := v.(*orderedjson.Object); ok {
				return o
			}
		}
	}
	return nil
}
func overlayObject(input json.RawMessage) *orderedjson.Object {
	if o := objectValue(input); o != nil {
		return o
	}
	o := orderedjson.New()
	v, _ := orderedjson.Decode(cloneRaw(input))
	o.Set("input", v)
	return o
}
func encodeRaw(v any) json.RawMessage { b, _ := orderedjson.Marshal(v); return b }
func seedInput(g Graph, input json.RawMessage) json.RawMessage {
	seed := orderedjson.New()
	for _, n := range g.Nodes {
		if n.Kind == "manual_trigger" {
			if p := objectValue(n.Params); p != nil {
				p.Range(func(k string, v any) bool {
					if v != nil {
						seed.Set(k, v)
					}
					return true
				})
			}
			break
		}
	}
	if o := objectValue(input); o != nil {
		o.Range(func(k string, v any) bool { seed.Set(k, v); return true })
	}
	if seed.Len() == 0 {
		return cloneRaw(input)
	}
	m := bindingFields(encodeRaw(seed))
	prompt, ok := stringSpec(m, "prompt")
	if !ok || strings.TrimSpace(prompt) == "" {
		if msg, ok := stringSpec(m, "msg"); ok && strings.TrimSpace(msg) != "" {
			seed.Set("prompt", msg)
		}
	}
	return encodeRaw(seed)
}
func (s *Service) drive(ctx context.Context, r *WorkflowRun, wf Workflow, scope RunScope, order []string) {
	var progress *workflowProgress
	defer func() { progress.Close() }()
	stopReviewBudget := false
	if s.o.Reviews != nil {
		defer func() {
			cleanup := context.WithoutCancel(ctx)
			if ctx.Err() != nil || stopReviewBudget || s.o.Store.IsCanceled(cleanup, r.ID) {
				s.stopRunReviewChildren(cleanup, r)
			}
		}()
	}
	provider := ""
	providerResolved := false
	if s.o.Providers != nil {
		ws, e := s.o.Workspaces.Get(ctx, r.WorkspaceID)
		if e != nil {
			s.failAdmission(ctx, r, e)
			return
		}
		provider = s.o.Providers.ResolveDefaultIgnoringSettingsError(ctx, &ws)
		providerResolved = true
	}
	budget := newActiveBudget(ctx, s.o.Clock, 10*time.Hour)
	budget.provider = provider
	budget.providerResolved = providerResolved
	hasGit := s.gitHost() != nil
	if s.o.API != nil || s.o.Agents != nil || s.o.Context != nil || hasGit || s.o.Database != nil {
		actor := s.runActor(ctx, r.ID, wf.CreatedBy)
		budget.actor = &actor
	}
	budgetCtx := budget.ctx
	s.mu.Lock()
	s.budgets[r.ID] = budget
	s.mu.Unlock()
	defer func() {
		stopReviewBudget = budgetCtx.Err() != nil
		budget.close()
		s.mu.Lock()
		delete(s.budgets, r.ID)
		s.mu.Unlock()
	}()
	input := seedInput(wf.Graph, r.Input)
	m := bindingFields(input)
	for _, key := range []string{"repos", "jira_ticket"} {
		if key == "jira_ticket" && s.o.Context != nil || key == "repos" && hasGit {
			continue
		}
		if raw, ok := m[key]; ok && string(raw) != "null" && string(raw) != "[]" && string(raw) != `""` {
			s.failAdmission(ctx, r, invalid("workflow context host unsupported in pure driver: "+key))
			return
		}
	}
	runSet := ScopeSet(wf.Graph, scope.StartNode, scope.OnlyNode, scope.AdoptStart)
	prior := cloneStates(r.Nodes)
	r.Nodes = make([]NodeRunState, len(wf.Graph.Nodes))
	outputs := map[string]json.RawMessage{}
	errored := map[string]bool{}
	inactive := map[string]bool{}
	for i, n := range wf.Graph.Nodes {
		r.Nodes[i] = NodeRunState{NodeID: n.ID, Status: NodePending}
		for _, p := range prior {
			settled := p.Status == NodeSuccess || p.Status == NodeError || p.Status == NodeSkipped
			if p.NodeID == n.ID && (runSet != nil && !runSet[n.ID] || scope.ContinueUnfinished && settled) {
				r.Nodes[i] = p
				if len(p.Output) > 0 {
					outputs[n.ID] = cloneRaw(p.Output)
				}
				if p.Status == NodeError {
					errored[n.ID] = true
				}
			}
		}
	}
	files := CreateRunContext(s.o.DataDir, r.ID)
	if hasGit {
		normalized, failures := s.isolateGitInput(budgetCtx, *r, input, files)
		if len(failures) > 0 {
			s.failGitIsolation(ctx, r, prior, "cannot isolate this run from your own checkout — "+strings.Join(failures, "; "))
			return
		}
		input = normalized
		m = bindingFields(input)
	}
	s.setRunInput(r.ID, input)
	for _, id := range order {
		for _, n := range wf.Graph.Nodes {
			if n.ID == id {
				if out, ok := outputs[id]; ok {
					sources := []string{}
					for _, e := range wf.Graph.Edges {
						if e.Target == id && outputs[e.Source] != nil && !inactive[e.ID] {
							sources = append(sources, e.Source)
						}
					}
					s.prune(wf.Graph, n, out, AssembleInput(sources, outputs, input), input, inactive, nil)
				}
			}
		}
	}
	// Adopted skipped nodes retain upstream poison; a pruned branch alone does not.
	for _, id := range order {
		if _, present := outputs[id]; present {
			continue
		}
		for _, state := range r.Nodes {
			if state.NodeID == id && state.Status == NodeSkipped {
				for _, edge := range wf.Graph.Edges {
					if edge.Target == id && errored[edge.Source] {
						errored[id] = true
					}
				}
			}
		}
	}
	if strings.TrimSpace(wf.Instructions) != "" {
		files.WriteInstructionsMD(wf.Instructions)
	}
	if prompt, ok := stringSpec(m, "prompt"); ok && strings.TrimSpace(prompt) != "" {
		files.WritePromptMD(prompt)
	}
	steps := []ContextStep{}
	for _, id := range order {
		if runSet == nil || runSet[id] {
			for _, n := range wf.Graph.Nodes {
				if n.ID == id {
					steps = append(steps, ContextStep{displayName(n), n.Kind})
				}
			}
		}
	}
	files.WriteBrief(RenderBrief(wf.Name, wf.Description, r.ID, input, files.Repos(), steps, files.HasFile(InstructionsFile), files.HasFile(PromptFile)))
	rev, e := s.o.Store.UpdateRunIf(ctx, r.ID, []RunStatus{RunPending}, RunRunning, r.Nodes, nil, false)
	if e != nil {
		return
	}
	if rev == nil {
		if s.o.Store.IsCanceled(s.ctx, r.ID) {
			_ = s.finish(s.ctx, r, files, true, false)
		}
		return
	}
	r.Status = RunRunning
	r.Rev = *rev
	s.emit(*r, nil)
	progress = newWorkflowProgress(s.ctx, s.o.Channels, ResolveWorkflowChatTarget(wf, input))
	budget.mu.Lock()
	budget.progress = progress
	budget.mu.Unlock()
	if progress != nil {
		goals := []string{}
		var values []json.RawMessage
		if json.Unmarshal(bindingFields(input)["goals"], &values) == nil {
			for _, v := range values {
				var value string
				if json.Unmarshal(v, &value) == nil && string(v) != "null" {
					goals = append(goals, value)
				}
			}
		}
		tail := ""
		if len(goals) > 0 {
			tail = "\n*Goals:* " + strings.Join(goals, "; ")
		}
		progress.Post(fmt.Sprintf("🚀 *%s* started — %d step(s) queued.%s", wf.Name, len(steps), tail))
	}

	stepNo := 0
	for _, id := range order {
		if s.stopped(budgetCtx, r.ID) {
			break
		}
		idx := -1
		var node Node
		for i, n := range wf.Graph.Nodes {
			if n.ID == id {
				idx = i
				node = n
				break
			}
		}
		if idx < 0 {
			continue
		}
		state := &r.Nodes[idx]
		adopted := state.Status != NodePending && (scope.ContinueUnfinished || runSet != nil && !runSet[id])
		if adopted {
			if state.Status == NodeSuccess || state.Status == NodeError {
				stepNo++
				if state.Status == NodeSuccess {
					files.AdoptStep(StepBaseName(stepNo, displayName(node), nil, nil), node.Kind)
				}
			}
			continue
		}
		skip := func(why string) { state.Status = NodeSkipped; state.Logs = []string{why}; _ = s.publish(ctx, r, state) }
		if runSet != nil && !runSet[id] {
			skip("outside run scope")
			continue
		}
		views := []EdgeView{}
		for _, edge := range wf.Graph.Edges {
			if edge.Target != id {
				continue
			}
			relevant := runSet == nil || runSet[edge.Source]
			if !relevant {
				for _, p := range prior {
					if p.NodeID == edge.Source && p.Status != NodePending {
						relevant = true
					}
				}
			}
			if relevant {
				_, has := outputs[edge.Source]
				views = append(views, EdgeView{Source: edge.Source, Errored: errored[edge.Source], HasOutput: has, EdgeActive: !inactive[edge.ID]})
			}
		}
		decision := DecideNode(views)
		if decision.Kind == DecisionErrorSkip {
			errored[id] = true
			skip("skipped (upstream did not succeed)")
			continue
		}
		if decision.Kind == DecisionBranchSkip {
			skip("skipped (branch not taken)")
			continue
		}
		nodeInput := AssembleInput(decision.Sources, outputs, input)
		state.Status = NodeRunning
		now := chronotime.Now()
		state.StartedAt = &now
		state.Logs = []string{"▶ " + node.Kind + " started"}
		stepCtx, skipStep := s.ownSkipStep(budgetCtx, r.ID, node)
		if e = s.publish(ctx, r, state); e != nil {
			return
		}
		if WorkflowReportable(node.Kind) {
			progress.Post("▶ *" + displayName(node) + "* started")
		}
		stepNo++
		base := StepBaseName(stepNo, displayName(node), nil, nil)
		started := time.Now()
		stepStarted := s.o.Clock.Now()
		out, logs, attempt, attemptStarted, err := s.attemptNode(stepCtx, r, idx, node, nodeInput, files, stepNo)
		skipped := s.leaveSkipStep(stepCtx, r.ID, skipStep)
		var skipLogs []string
		if skipped {
			skipLogs = s.retireSkipChildren(stepCtx, skipStep)
		}
		if s.ctx.Err() != nil {
			return
		}
		if s.o.Store.IsCanceled(s.ctx, r.ID) {
			break
		}
		if budgetCtx.Err() != nil {
			state.Status = NodeError
			msg := "workflow active time budget exhausted"
			state.Error = &msg
			break
		}
		if node.Kind == "human_approval" && s.consumeSkip(r.ID, id) {
			state.Logs = append(state.Logs, "⚠ skip ignored — an approval step must be approved or rejected")
		} else if s.consumeSkip(r.ID, id) || skipped {
			settled := *state
			settled.Logs = append(append([]string(nil), state.Logs...), skipLogs...)
			settled.Status = NodeSkipped
			settled.Error = nil
			settled.Activity = nil
			settled.Logs = append(settled.Logs, "⏭ skipped via chat command")
			settled.Output = json.RawMessage(`{"skipped":true,"note":"skipped via chat command"}`)
			for _, edge := range wf.Graph.Edges {
				if edge.Source == id && edge.Condition != nil {
					inactive[edge.ID] = true
					settled.Logs = append(settled.Logs, "edge → "+edge.Target+" not taken (step skipped)")
				}
			}
			settled.Logs = agentrun.CapNodeLogs(settled.Logs, 200)
			elapsed := uint64(max(0, s.o.Clock.Now().Sub(stepStarted).Milliseconds()))
			settled.DurationMS = &elapsed
			committed, e := s.commitSkippedStep(s.ctx, r, idx, settled)
			if e != nil {
				return
			}
			if !committed {
				if s.o.Store.IsCanceled(s.ctx, r.ID) {
					break
				}
				return
			}
			outputs[id] = cloneRaw(state.Output)
			continue
		}
		state.Attempts = &attempt
		elapsed := uint64(time.Since(started).Milliseconds())
		state.DurationMS = &elapsed
		state.Logs = append(state.Logs, logs...)
		if err != nil {
			state.Status = NodeError
			msg := err.Error()
			state.Error = &msg
			state.Logs = append(state.Logs, "✗ "+msg)
			state.Logs = append(state.Logs, files.PersistStep(base, node.Kind, displayName(node), json.RawMessage(`null`), state.Logs, &msg, &attemptStarted)...)
			errored[id] = true
		} else {
			state.Output = cloneRaw(out)
			state.Error = OutcomeError(out)
			state.Status = NodeSuccess
			if state.Error != nil {
				state.Status = NodeError
				errored[id] = true
			}
			for _, warning := range ValidateNodeOutput(node.Kind, out) {
				state.Logs = append(state.Logs, "⚠ "+warning)
			}
			state.Logs = append(state.Logs, files.PersistStep(base, node.Kind, displayName(node), out, state.Logs, state.Error, &attemptStarted)...)
			MergePublishedRefs(files, out)
			s.prune(wf.Graph, node, out, nodeInput, input, inactive, &state.Logs)
			outputs[id] = cloneRaw(out)
		}

		if WorkflowReportable(node.Kind) {
			if err != nil {
				progress.Post("❌ *" + displayName(node) + "* failed — " + textutil.ClipBytesOnCharBoundary(err.Error(), 200))
			} else if state.Error == nil {
				line := fmt.Sprintf("✅ *%s* done (%.1fs)", displayName(node), float64(elapsed)/1000)
				if summary := WorkflowBriefSummary(out); summary != nil {
					line += "\n" + *summary
				}
				progress.Post(line)
			}
		}
		if WorkflowReportable(node.Kind) || node.Kind == "review_run" {
			progress.PostStepFile(files, base)
		}
		state.Logs = agentrun.CapNodeLogs(state.Logs, 200)
		if e = s.publish(s.ctx, r, state); e != nil {
			return
		}
	}
	if s.ctx.Err() != nil {
		return
	}
	if budgetDeadline(budgetCtx) {
		for i := range r.Nodes {
			if r.Nodes[i].Status == NodeRunning {
				r.Nodes[i].Status = NodeError
				r.Nodes[i].Error = copyPtr(ptrString("workflow active time budget exhausted"))
			} else if r.Nodes[i].Status == NodePending {
				r.Nodes[i].Status = NodeSkipped
			}
		}
	}
	// Source finalization stops children before terminal writes/events. The
	// outer defer repeats this idempotently for early exits and Close.
	if s.o.Reviews != nil && (budgetDeadline(budgetCtx) || s.o.Store.IsCanceled(s.ctx, r.ID)) {
		s.stopRunReviewChildren(context.WithoutCancel(ctx), r)
	}
	_ = s.finish(s.ctx, r, files, s.o.Store.IsCanceled(s.ctx, r.ID), budgetDeadline(budgetCtx))
}
func ptrString(v string) *string { return &v }
func (s *Service) prune(g Graph, node Node, out, input, run json.RawMessage, inactive map[string]bool, logs *[]string) {
	cx := orderedjson.New()
	cx.Set("output", out)
	cx.Set("input", input)
	cx.Set("node", struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Name string `json:"name"`
	}{node.ID, node.Kind, node.Name})
	cx.Set("run", struct {
		Input json.RawMessage `json:"input"`
	}{run})
	raw := encodeRaw(cx)
	for _, e := range g.Edges {
		if e.Source == node.ID && e.Condition != nil && !expr.EvalBool(*e.Condition, raw) {
			inactive[e.ID] = true
			if logs != nil {
				*logs = append(*logs, fmt.Sprintf("edge → %s not taken (%s)", e.Target, *e.Condition))
			}
		}
	}
}
func (s *Service) attemptNode(ctx context.Context, run *WorkflowRun, index int, node Node, input json.RawMessage, files *RunContextFiles, step int) (out json.RawMessage, logs []string, attempt uint32, started time.Time, err error) {
	ctx = context.WithValue(ctx, agentScopeKey{}, &agentNodeScope{run: run, index: index})
	runID := run.ID
	p := ResolveRetry(node)
	backoff := p.BackoffMS
	limit := p.MaxAttempts + 1
	for {
		attempt++
		started = time.Now()
		run.Nodes[index].Logs = append(run.Nodes[index].Logs, fmt.Sprintf("%s — attempt %d/%d", displayName(node), attempt, limit))
		a := attempt
		run.Nodes[index].Attempts = &a
		if e := s.publish(ctx, run, &run.Nodes[index]); e != nil {
			return nil, logs, attempt, started, e
		}
		if s.stopped(ctx, runID) {
			return nil, logs, attempt, started, context.Canceled
		}
		var lines []string
		if node.Kind == "loop" {
			var result checkpointOutcome
			result, err = s.executeCheckpoint(ctx, runID, node, input, files, step, node.ID, 0, 0)
			out, lines = result.Output, result.Logs
		} else {
			out, lines, err = s.executePure(ctx, runID, node, input, files, step)
		}
		logs = append(logs, lines...)
		if context.Cause(ctx) == errSkipStep || err == nil || !IsRetryable(node.Kind) {
			return
		}
		wait := RetryBackoff(err.Error(), p, attempt, backoff, uint64(time.Now().Nanosecond())%5000)
		if wait == nil {
			return
		}
		limit = wait.MaxAttempts + 1
		run.Nodes[index].Logs = append(run.Nodes[index].Logs, fmt.Sprintf("↻ retry %d/%d in %ds (%s)", attempt+1, limit, wait.SleepMS/1000, wait.Reason))
		if e := s.publish(ctx, run, &run.Nodes[index]); e != nil {
			return nil, logs, attempt, started, e
		}
		if e := sleep(ctx, s.o.Clock, time.Duration(wait.SleepMS)*time.Millisecond); e != nil {
			return nil, logs, attempt, started, e
		}
		backoff = uint64(math.Min(60000, math.Max(1, float64(wait.SleepMS)*p.Factor)))
	}
}
func (s *Service) executePure(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles, step int) (json.RawMessage, []string, error) {
	if s.stopped(ctx, runID) {
		return nil, nil, context.Canceled
	}
	switch node.Kind {
	case "self_improve":
		return s.executeSelfImprove(ctx, runID, node)
	case "review_run":
		return s.executeReviewRun(ctx, runID, node, input, files)
	case "channel_notify":
		return s.executeChannelNotify(ctx, runID, node, input)
	case "broker_peek":
		return s.executeBrokerPeek(ctx, node)
	case "db_query":
		return s.executeDatabaseQuery(ctx, runID, node)
	case "product_publish":
		return s.executePublication(ctx, runID, node, input)
	case "product_analyze", "product_rewrite", "product_plan":
		return s.executeProduct(ctx, runID, node, input, files, step)
	case "swarm_task":
		return s.executeSwarmTask(ctx, node, input)
	case "game_engine":
		out, logs := workflowGameScaffold(node, input)
		return out, logs, nil
	case "verifier":
		return workflowVerifyGame(input)
	case "canvas":
		return s.executeCanvas(ctx, runID, node, input)
	case "git_pr":
		return s.executeGitPR(ctx, runID, node, input, files)
	case "prepare_context":
		return s.executePrepareContext(ctx, runID, node, input, files, step)
	case "agent_prompt":
		return s.executeAgentPrompt(ctx, runID, node, input, files, step)
	case "api_run":
		return s.executeAPIRun(ctx, runID, node)
	case "http_request":
		return s.executeHTTPRequest(ctx, node)
	case "delay":
		ms := unsignedParam(node.Params, "ms", 0)
		ms = min(ms, 10000)
		if e := sleep(ctx, s.o.Clock, time.Duration(ms)*time.Millisecond); e != nil {
			return nil, nil, e
		}
		return cloneRaw(input), []string{fmt.Sprintf("waited %dms", ms)}, nil
	case "budget_gate":
		return s.executeBudgetGate(ctx, runID, node)
	case "human_approval":
		return s.executeApproval(ctx, runID, node, input)
	case "manual_trigger":
		return cloneRaw(input), nil, nil
	case "log":
		line, _ := valueWire(input)
		line = textutil.ClipBytes(line, 500)
		return cloneRaw(input), []string{"log: " + line}, nil
	case "transform":
		base := overlayObject(input)
		params := objectValue(node.Params)
		if params != nil {
			if patch, ok := params.Get("json"); ok {
				if obj, ok := patch.(*orderedjson.Object); ok {
					obj.Range(func(k string, v any) bool { base.Set(k, v); return true })
				}
			}
		}
		return encodeRaw(base), nil, nil
	case "condition":
		expression := "true"
		if v, ok := stringSpec(bindingFields(node.Params), "expr"); ok {
			expression = v
		}
		value, e := expr.Eval(expression, input)
		if e != nil {
			return nil, nil, core.Error{Kind: core.Invalid, Detail: "condition: " + e.Error()}
		}
		result := expr.Truthy(value)
		base := overlayObject(input)
		base.Set("result", result)
		base.Set("value", value)
		return encodeRaw(base), []string{fmt.Sprintf("condition `%s` → %t", expression, result)}, nil
	case "loop":
		return s.executeLoop(ctx, runID, node, input, files, step)
	default:
		return nil, nil, core.Error{Kind: core.Invalid, Detail: "unsupported workflow node kind in pure driver: " + node.Kind}
	}
}
