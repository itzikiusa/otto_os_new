package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/expr"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"strings"
	"time"
)

type checkpointOutcome struct {
	Output  json.RawMessage
	Logs    []string
	Adopted bool
}

func (s *Service) executeCheckpoint(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles, step int, loopID string, iteration, index uint64) (checkpointOutcome, error) {
	cp := WorkflowCheckpoint{NodeID: node.ID, LoopID: loopID, Iteration: iteration, StepIndex: index, Kind: node.Kind, Name: displayName(node), Status: NodePending, Input: cloneRaw(input), UpdatedAt: chronotime.Now()}
	policy := ResolveRetry(node)
	previous, e := s.o.Store.Checkpoint(ctx, runID, node.ID)
	if e != nil {
		return checkpointOutcome{}, e
	}
	if previous != nil {
		cp = *previous
		if cp.Status == NodeSuccess || cp.Status == NodeError && OutcomeError(cp.Output) != nil {
			return checkpointOutcome{cloneRaw(cp.Output), []string{fmt.Sprintf("✓ adopted checkpoint: %s (attempt %d)", cp.Name, cp.Attempts)}, true}, nil
		}
		if cp.Status == NodeRunning && node.Kind != "loop" && !RestartResumableKind(node.Kind) {
			return checkpointOutcome{}, conflict(cp.Name + " was interrupted with an unknown outcome; inspect it and explicitly retry the failed step")
		}
		if cp.Status == NodeError {
			message := "step failed"
			if cp.Error != nil {
				message = *cp.Error
			}
			if RetryBackoff(message, policy, cp.Attempts, policy.BackoffMS, 0) == nil {
				if cp.Error == nil {
					message = "loop retry budget exhausted"
				}
				return checkpointOutcome{}, core.Error{Kind: core.Upstream, Detail: message}
			}
		}
	}
	limit := policy.MaxAttempts + 1
	if cp.Error != nil && RetryClass(*cp.Error) != "" && policy.MaxAttempts > 0 {
		limit = max(limit, 5)
	}
	for {
		if s.stopped(ctx, runID) {
			return checkpointOutcome{}, context.Canceled
		}
		cp.Status = NodeRunning
		cp.Output = nil
		cp.Error = nil
		cp.Attempts++
		cp.UpdatedAt = chronotime.Now()
		if e = s.o.Store.SaveCheckpoint(ctx, runID, cp); e != nil {
			return checkpointOutcome{}, e
		}
		attemptLine := fmt.Sprintf("%s — attempt %d/%d (iteration %d)", cp.Name, cp.Attempts, limit, cp.Iteration)
		var out json.RawMessage
		var logs []string
		var err error
		if node.Kind == "check" {
			out, logs, err = s.executeExprCheck(ctx, runID, node, input, loopID, iteration, index)
		} else {
			out, logs, err = s.executePure(ctx, runID, node, input, files, step)
		}
		if err == nil {
			cp.Error = OutcomeError(out)
			cp.Status = NodeSuccess
			if cp.Error != nil {
				cp.Status = NodeError
			}
			cp.Output = cloneRaw(out)
			logs = append(logs, fmt.Sprintf("✓ checkpoint saved after attempt %d", cp.Attempts))
			cp.Logs = append(cp.Logs, logs...)
			cp.UpdatedAt = chronotime.Now()
			if e = s.o.Store.SaveCheckpoint(ctx, runID, cp); e != nil {
				return checkpointOutcome{}, e
			}
			return checkpointOutcome{out, append([]string{attemptLine}, cp.Logs...), false}, nil
		}
		cp.Status = NodeError
		msg := err.Error()
		cp.Error = &msg
		cp.Logs = append(cp.Logs, fmt.Sprintf("attempt %d: %s", cp.Attempts, msg))
		cp.UpdatedAt = chronotime.Now()
		if e = s.o.Store.SaveCheckpoint(ctx, runID, cp); e != nil {
			return checkpointOutcome{}, e
		}
		if !IsRetryable(node.Kind) {
			return checkpointOutcome{}, err
		}
		backoff := uint64(math.Min(60000, float64(policy.BackoffMS)*math.Pow(policy.Factor, float64(cp.Attempts-1))))
		wait := RetryBackoff(msg, policy, cp.Attempts, backoff, 0)
		if wait == nil {
			return checkpointOutcome{}, err
		}
		limit = wait.MaxAttempts + 1
		cp.Logs = append(cp.Logs, fmt.Sprintf("%s — ↻ retry %d/%d in %dms (iteration %d; %s)", cp.Name, cp.Attempts+1, limit, wait.SleepMS, cp.Iteration, wait.Reason))
		if e = s.o.Store.SaveCheckpoint(ctx, runID, cp); e != nil {
			return checkpointOutcome{}, e
		}
		if e := sleep(ctx, s.o.Clock, time.Duration(wait.SleepMS)*time.Millisecond); e != nil {
			return checkpointOutcome{}, e
		}
	}
}
func (s *Service) executeLoop(ctx context.Context, runID string, node Node, input json.RawMessage, files *RunContextFiles, stepNo int) (json.RawMessage, []string, error) {
	progress := s.runProgress(runID)
	params := bindingFields(node.Params)
	maxIterations := uint64(3)
	if raw := params["max_iterations"]; len(raw) > 0 && raw[0] >= '0' && raw[0] <= '9' {
		var v uint64
		if json.Unmarshal(raw, &v) == nil {
			maxIterations = v
		}
	}
	maxIterations = max(1, min(10, maxIterations))
	until, _ := stringSpec(params, "until")
	var steps []json.RawMessage
	_ = json.Unmarshal(params["steps"], &steps)
	if len(steps) == 0 {
		return nil, nil, invalid("loop: requires at least one step")
	}
	var continueOnError bool
	_ = json.Unmarshal(params["continue_on_error"], &continueOnError)
	slugs := []string{}
	names := []string{}
	for i, step := range steps {
		name, ok := stringSpec(bindingFields(step), "name")
		if !ok {
			name = fmt.Sprintf("step%d", i)
		}
		names = append(names, name)
		slugs = append(slugs, Slug(name))
	}
	base := objectValue(input)
	if base == nil {
		base = orderedjson.New()
	}
	last := cloneRaw(input)
	logs := []string{}
	history := []json.RawMessage{}
	refs := orderedjson.New()
	satisfied := false
	iterations := uint64(0)
	var iterationError *string
	for i := uint64(1); i <= maxIterations; i++ {
		iterations = i
		if s.stopped(ctx, runID) {
			logs = append(logs, "loop: canceled")
			break
		}
		thread := cloneRaw(last)
		stepOutputs := orderedjson.New()
		iterationError = nil
		logs = append(logs, fmt.Sprintf("🔁 iteration %d/%d", i, maxIterations))
		progress.Post(fmt.Sprintf("🔁 *Iteration %d/%d*", i, maxIterations))
		for k, raw := range steps {
			m := bindingFields(raw)
			kind, _ := stringSpec(m, "kind")
			if kind == "loop" {
				return nil, logs, invalid("loop: nested loops are not allowed")
			}
			name := names[k]
			if WorkflowReportable(kind) {
				progress.Post("› ▶ " + name + " started")
			}
			merged := objectValue(encodeRaw(base))
			if t := objectValue(thread); t != nil {
				t.Range(func(k string, v any) bool { merged.Set(k, v); return true })
			}
			merged.Set("_iteration", i)
			if kind == "check" {
				merged.Set("_steps", stepOutputs)
			}
			stepInput := encodeRaw(merged)
			sub := Node{ID: fmt.Sprintf("%s#%d.%d", node.ID, i, k), Kind: kind, Name: name, Params: cloneRaw(m["params"])}
			if p, e := ParseRetryPolicy(m["retry"]); e == nil {
				sub.Retry = &p
			}
			var inner *int
			dups := 0
			for _, slug := range slugs {
				if slug == slugs[k] {
					dups++
				}
			}
			if dups > 1 {
				j := k
				inner = &j
			}
			fileBase := StepBaseName(stepNo, name, &i, inner)
			started := time.Now()
			childCtx := ctx
			if parent, ok := ctx.Value(agentScopeKey{}).(*agentNodeScope); ok {
				child := *parent
				iteration := i
				child.iteration = &iteration
				child.innerIndex = inner
				childCtx = context.WithValue(ctx, agentScopeKey{}, &child)
			}
			outcome, e := s.executeCheckpoint(childCtx, runID, sub, stepInput, files, stepNo, node.ID, i, uint64(k))
			if context.Cause(ctx) == errSkipStep {
				return nil, logs, errSkipStep
			}
			if e != nil {
				line := fmt.Sprintf("  [%d/%s] ✗ %s", i, name, e)
				logs = append(logs, line)
				msg := e.Error()
				files.PersistStep(fileBase, kind, name, json.RawMessage(`null`), []string{"✗ " + msg}, &msg, &started)
				if WorkflowReportable(kind) {
					progress.Post("› ❌ " + name + " failed — " + textutil.ClipBytesOnCharBoundary(e.Error(), 200))
				}
				if WorkflowReportable(kind) || kind == "review_run" {
					progress.PostStepFile(files, fileBase)
				}
				v := fmt.Sprintf("loop step '%s' failed at iteration %d: %s", name, i, e)
				iterationError = &v
				break
			}
			out := outcome.Output
			slogs := outcome.Logs
			if outcome.Adopted && files.HasFile(fileBase+".md") {
				if OutcomeError(out) == nil {
					files.AdoptStep(fileBase, kind)
				}
			} else {
				slogs = append(slogs, files.PersistStep(fileBase, kind, name, out, slogs, OutcomeError(out), &started)...)
			}
			for _, l := range slogs {
				logs = append(logs, fmt.Sprintf("  [%d/%s] %s", i, name, l))
			}
			stepOutputs.Set(name, out)
			MergePublishedRefs(files, out)
			om := bindingFields(out)
			if rid, ok := stringSpec(om, "repo_id"); ok && strings.TrimSpace(rid) != "" {
				ref := orderedjson.New()
				ref.Set("repo_id", rid)
				ref.Set("base", cloneRaw(om["base"]))
				ref.Set("worktree", cloneRaw(om["worktree"]))
				refs.Set(rid, ref)
			}
			last = cloneRaw(out)
			if failure := OutcomeError(out); failure != nil {
				v := fmt.Sprintf("loop step '%s' failed at iteration %d: %s", name, i, *failure)
				iterationError = &v
				break
			}
			thread = cloneRaw(out)
			if WorkflowReportable(kind) {
				line := "› ✅ " + name + " done"
				if brief := WorkflowBriefSummary(out); brief != nil {
					line += "\n" + *brief
				}
				progress.Post(line)
			}
			if WorkflowReportable(kind) || kind == "review_run" {
				progress.PostStepFile(files, fileBase)
			}
			if kind == "check" {
				verdict, _ := stringSpec(om, "verdict")
				if verdict == "achieved" && string(om["all_met"]) == "true" {
					satisfied = true
					break
				}
			}
		}
		iteration := orderedjson.New()
		iteration.Set("iteration", i)
		iteration.Set("last", last)
		iteration.Set("steps", stepOutputs)
		iteration.Set("input", input)
		iteration.Set("error", iterationError)
		cx := encodeRaw(iteration)
		history = append(history, cx)
		if satisfied {
			break
		}
		if iterationError != nil {
			if continueOnError {
				continue
			}
			break
		}
		if until != "" && expr.EvalBool(until, cx) {
			satisfied = true
			logs = append(logs, fmt.Sprintf("loop: `%s` satisfied at iteration %d", until, i))
			break
		}
	}
	if until != "" && !satisfied {
		logs = append(logs, fmt.Sprintf("loop: reached max_iterations (%d) without satisfying `%s`", maxIterations, until))
	}
	out := orderedjson.New()
	out.Set("iterations", iterations)
	out.Set("satisfied", satisfied)
	out.Set("last", last)
	out.Set("history", history)
	if iterationError != nil {
		out.Set("_workflow_error", *iterationError)
	}
	repoValues := []any{}
	refs.Range(func(_ string, v any) bool { repoValues = append(repoValues, v); return true })
	if len(repoValues) > 0 {
		if first, ok := repoValues[0].(*orderedjson.Object); ok {
			for _, k := range []string{"repo_id", "base", "worktree"} {
				v, _ := first.Get(k)
				out.Set(k, v)
			}
		}
		out.Set("repos", repoValues)
	}
	return encodeRaw(out), logs, nil
}
