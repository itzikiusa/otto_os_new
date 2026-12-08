package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"otto/internal/settings"
	"strings"
	"time"
)

func (s *Service) reviewAssociations(ctx context.Context, id string, agents []review.AgentState) {
	scope, _ := ctx.Value(agentScopeKey{}).(*agentNodeScope)
	if scope == nil || scope.run == nil || scope.index < 0 || scope.index >= len(scope.run.Nodes) {
		return
	}
	live := &scope.run.Nodes[scope.index]
	appendOnce := func(values *[]string, v string) {
		for _, old := range *values {
			if old == v {
				return
			}
		}
		*values = append(*values, v)
	}
	appendOnce(&live.ReviewIDs, id)
	for _, a := range agents {
		if a.SessionID != nil {
			appendOnce(&live.Sessions, *a.SessionID)
		}
	}
	_ = s.publish(ctx, scope.run, live)
}
func (s *Service) stopReviewChild(ctx context.Context, h *WorkflowReviewHost, id string) {
	// Cleanup is synchronous and owned by the driver; canceled node deadlines
	// must not prevent actual Review.Cancel from reading and signaling its child.
	owned := context.WithoutCancel(ctx)
	_ = h.Runtime.Cancel(owned, id)
	_ = h.Runtime.WaitForReview(owned, id)
}
func (s *Service) stopRunReviewChildren(ctx context.Context, run *WorkflowRun) {
	h := s.o.Reviews
	if h == nil {
		return
	}
	ids := map[string]bool{}
	for _, n := range run.Nodes {
		for _, id := range n.ReviewIDs {
			ids[id] = true
		}
	}
	if cps, e := s.o.Store.Checkpoints(ctx, run.ID); e == nil {
		for _, cp := range cps {
			if cp.Kind == "review_run" {
				if id, ok := stringSpec(bindingFields(cp.Output), "review_id"); ok {
					ids[id] = true
				}
			}
		}
	}
	for id := range ids {
		s.stopReviewChild(ctx, h, id)
	}
}
func (s *Service) awaitWorkflowReview(ctx context.Context, h *WorkflowReviewHost, runID, id, tag string, await bool, seconds uint64) (string, []string, error) {
	status := "running"
	logs := []string{}
	sub := s.o.Events.Subscribe()
	defer sub.Close()
	if !await {
		if _, agents, e := h.Runtime.Repository().ReviewAgents(ctx, id); e == nil {
			s.reviewAssociations(ctx, id, agents)
		}
		return status, logs, nil
	}
	// Source's 10h active run budget is the outer backstop. Avoid overflowing a
	// Go nanosecond duration when a JSON u64 seconds value exceeds its range.
	duration := AgentStallDuration(encodeRaw(seconds))
	deadline := time.Now().Add(duration)
	for {
		if st, agents, e := h.Runtime.Repository().ReviewAgents(ctx, id); e == nil {
			s.reviewAssociations(ctx, id, agents)
			if st == review.ReviewDone || st == review.ReviewError || st == review.ReviewCancelled {
				return string(st), logs, nil
			}
		}
		if s.stopped(ctx, runID) {
			s.stopReviewChild(ctx, h, id)
			return "", logs, core.Error{Kind: core.Internal, Detail: "run canceled"}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			logs = append(logs, "review_run"+tag+": timed out waiting for review")
			s.stopReviewChild(ctx, h, id)
			return "timeout", logs, nil
		}
		wait := min(5*time.Second, remaining)
		wake, cancel := context.WithTimeout(ctx, wait)
		for {
			event, e := sub.Recv(wake)
			if e != nil {
				if errors.Is(e, events.ErrClosed) {
					<-wake.Done()
				}
				break
			}
			if changed, ok := event.(events.ReviewChanged); ok && changed.ReviewID == id {
				break
			}
		}
		cancel()
	}
}
func (s *Service) executeReviewRun(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles) (json.RawMessage, []string, error) {
	h := s.o.Reviews
	if h == nil {
		return nil, nil, invalid("unsupported workflow node kind in pure driver: review_run (actual Review workflow host unavailable)")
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
	original := s.runInput(runID, wf, r)
	p := bindingFields(node.Params)
	mode, modeSource := ResolveWorkflowReviewMode(original, node.Params)
	if mode == nil {
		var repo *string
		if value, ok := stringSpec(p, "repo_id"); ok && strings.TrimSpace(value) != "" {
			value = strings.TrimSpace(value)
			repo = &value
		}
		actual, source := h.Runtime.EffectiveReviewMode(ctx, repo)
		mode = &actual
		modeSource = source
	}
	modeLine := fmt.Sprintf("review_run: mode %s (%s)", *mode, modeSource)
	// Publish source mode before target resolution, including its failure path.
	scope, _ := ctx.Value(agentScopeKey{}).(*agentNodeScope)
	if scope != nil && scope.run != nil && scope.index >= 0 && scope.index < len(scope.run.Nodes) {
		live := &scope.run.Nodes[scope.index]
		base := append([]string(nil), live.Logs...)
		live.Logs = append(live.Logs, modeLine)
		_ = s.publish(ctx, scope.run, live)
		defer func() { live.Logs = base }()
	}
	logs := []string{modeLine}
	runCWD := ws.RootPath
	seed := bindingFields(original)
	if cwd, ok := stringSpec(seed, "working_directory"); ok && strings.TrimSpace(cwd) != "" {
		runCWD = expandAgentTilde(cwd, h.Home)
	}
	targets, pre, e := h.resolveTargets(ctx, r.WorkspaceID, node.Params, input, files, runCWD, prBase(seed, nil))
	logs = append(logs, pre...)
	if e != nil {
		return nil, logs, e
	}
	plan, contextLogs := BuildWorkflowReviewPlan(node.Params, input, files, h.Runtime.DefaultReviewProvider(ctx))
	logs = append(logs, contextLogs...)
	outs := []*orderedjson.Object{}
	var iteration *uint64
	if scope != nil {
		iteration = scope.iteration
	}
	for index, target := range targets {
		if s.stopped(ctx, runID) {
			return nil, logs, context.Canceled
		}
		repo, e := h.gitHost().GetRepo(ctx, target.RepoID)
		label := target.Label
		if e != nil {
			msg := fmt.Sprintf("review_run [%s]: repo: %v", label, e)
			if len(targets) > 1 {
				logs = append(logs, msg)
				continue
			}
			return nil, logs, core.Error{Kind: core.NotFound, Detail: msg}
		}
		if label == "" {
			label = repo.Name
		}
		tag := ""
		if len(targets) > 1 {
			tag = fmt.Sprintf(" [%s %d/%d]", label, index+1, len(targets))
		}
		launched, e := s.launchWorkflowReview(ctx, h, runID, node, input, iteration, index, label, review.BranchReviewRequest{RepoID: target.RepoID, WorktreePath: target.Worktree, Base: target.Base, ConfigOverride: plan.ConfigOverride, JiraContext: plan.JiraContext, RunContext: plan.RunContext, ModeOverride: mode})
		if e != nil {
			if ctx.Err() != nil {
				return nil, logs, e
			}
			if len(targets) > 1 {
				logs = append(logs, fmt.Sprintf("review_run%s: %v", tag, e))
				continue
			}
			return nil, logs, e
		}
		s.reviewAssociations(ctx, launched.ID, nil)
		action := "started"
		if launched.Adopted {
			action = "adopted"
		}
		iter := uint64(0)
		if iteration != nil {
			iter = *iteration
		}
		logs = append(logs, fmt.Sprintf("review_run%s: %s review %s (%s vs %s; iteration %d)", tag, action, launched.ID, target.Worktree, launched.Base, iter))
		if launched.NoChanges {
			logs = append(logs, fmt.Sprintf("review_run%s: EMPTY diff vs %s — 0 reviewers ran; this is NOT a clean review. Check the base branch: a run that declares the PR's own source branch as the base diffs it against itself.", tag, launched.Base))
		}
		status, lines, e := s.awaitWorkflowReview(ctx, h, runID, launched.ID, tag, plan.Await, plan.TimeoutSeconds)
		logs = append(logs, lines...)
		if e != nil {
			return nil, logs, e
		}
		total, open, blocker := h.Runtime.ReviewFindingsCounts(ctx, launched.ID)
		bugs, warns, infos := h.Runtime.ReviewOpenCountsBySeverity(ctx, launched.ID)
		score := ReviewScore(bugs, warns, infos, plan.Weights, launched.NoChanges)
		var goalsScore *int64
		var goals any = []any{}
		if len(plan.Goals) > 0 && !launched.NoChanges {
			provider, ok := stringSpec(bindingFields(p["summarizer"]), "provider")
			if !ok || strings.TrimSpace(provider) == "" {
				provider = h.Runtime.DefaultReviewProvider(ctx)
				if len(plan.Providers) > 0 {
					provider = plan.Providers[0]
				}
			}
			prompt := fmt.Sprintf("Assess whether each goal below is met for the repository at `%s` (review the code/tests). Reply with ONLY JSON of the form {\"goals\":[{\"goal\":\"...\",\"met\":true,\"score\":0,\"note\":\"...\"}],\"score\":0} where each score and the overall score are 0–100.\n\nGoals:\n- %s", target.Worktree, strings.Join(plan.Goals, "\n- "))
			stall, _ := settings.New(s.o.Store.db).Get(ctx, "wf_step_stall_secs")
			spec := BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: wf.Name, RunID: runID, Provider: provider, Prompt: prompt, CWD: target.Worktree, Node: node, StuckAfter: AgentStallDuration(stall)})
			metadata := objectValue(spec.Request.Meta)
			metadata.Remove("model")
			spec.Request.Meta = encodeRaw(metadata)
			result, agentLogs, err := s.runNodeAgent(ctx, r, wf, ws, node, spec)
			logs = append(logs, agentLogs...)
			if err != nil {
				logs = append(logs, fmt.Sprintf("review_run%s: goals eval failed: %v", tag, err))
				v := score
				goalsScore = &v
				goals = []any{reviewNote("goals eval failed")}
			} else {
				v, detail := ReviewGoalsFromReply(result.Reply, score)
				goalsScore = &v
				goals = detail
			}
		}
		finalScore := ReviewBlendedScore(score, goalsScore)
		row, rowErr := h.Runtime.Repository().ReviewHead(ctx, launched.ID)
		allow := false
		_ = json.Unmarshal(p["allow_summary_fallback"], &allow)
		coverage := rowErr == nil && WorkflowReviewCoverageComplete(row, allow)
		verdict := ReviewVerdictFor(status, coverage, launched.NoChanges, finalScore, plan.Threshold, launched.Base)
		suffix := ""
		if goalsScore != nil {
			suffix = fmt.Sprintf(", goals %d", *goalsScore)
		}
		logs = append(logs, fmt.Sprintf("review_run%s: score %d (review %d%s) — %s", tag, finalScore, score, suffix, verdict.Reason))
		advisory := uint64(0)
		if open > blocker {
			advisory = open - blocker
		}
		commands := []string{}
		for _, c := range plan.Checks {
			commands = append(commands, c.Command)
		}
		out := objectValue(encodeRaw(map[string]any{"review_id": launched.ID, "status": status, "repo_id": target.RepoID, "base": launched.Base, "worktree": target.Worktree, "total": total, "open": open, "blocking": int64(blocker), "advisory": int64(advisory), "severity": map[string]uint64{"bug": bugs, "warn": warns, "info": infos}, "review_score": score, "goals_score": goalsScore, "goals": goals, "checks_requested": commands, "score": finalScore, "threshold": plan.Threshold, "passed": verdict.Passed, "no_changes": launched.NoChanges, "coverage_complete": coverage, "reason": verdict.Reason, "findings": h.Runtime.ReviewFindingBriefs(ctx, launched.ID, 10), "providers": plan.Providers, "lenses": plan.Lenses}))
		outs = append(outs, out)
	}
	if len(outs) == 0 {
		return nil, logs, core.Error{Kind: core.Upstream, Detail: "review_run: no declared repo could be reviewed (" + strings.Join(logs, "; ") + ")"}
	}
	out, passed := ReviewAggregateOutputs(outs, len(targets))
	require := false
	_ = json.Unmarshal(p["require_pass"], &require)
	if require && !passed {
		reason := "one or more required review targets did not pass"
		if len(targets) <= 1 {
			reason, _ = reviewObjectGet(out, "reason").(string)
			if reason == "" {
				reason = "review did not pass"
			}
		}
		out.Set("_workflow_error", "review_run: "+reason+" (require_pass)")
	}
	return encodeRaw(out), logs, nil
}
