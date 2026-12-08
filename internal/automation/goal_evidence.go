package automation

import (
	"context"
	"fmt"
	"os"
	"otto/internal/commandrun"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/transcript"
	"strings"
	"unicode/utf8"
)

type goalVerifyCapture struct {
	Criterion, Command string
	Run                commandrun.CmdRun
}

func (s *GoalService) evaluate(ctx context.Context, loop GoalLoop, iteration, cwd string, summaries []string, h *GoalControl) (GoalLoopEvaluation, []goalVerifyCapture) {
	text, e := s.o.Roles.Run(ctx, loop, iteration, "Evaluator", loop.Config.Evaluator, goalEvaluatorPrompt(loop, summaries), cwd, goalPhaseBudget(loop))
	evaluation := fallbackGoalEvaluation("evaluator produced no parseable verdict")
	if e != nil {
		evaluation = fallbackGoalEvaluation("evaluator turn failed: " + e.Error())
	} else if parsed := ParseEvaluation(text); parsed != nil {
		evaluation = *parsed
	}
	captures := []goalVerifyCapture{}
	for _, criterion := range loop.Definition.AcceptanceCriteria {
		if h.stopped() {
			break
		}
		if criterion.VerifyKind != "command" {
			continue
		}
		command := goalVerifyCommand(criterion.VerifyCmd)
		if command == nil {
			setGoalCriterion(&evaluation, criterion.ID, false, "verify command is missing")
			continue
		}
		// commandrun owns the sole existing dual-pipe/process-group mechanism.
		// The enclosing controller context and interrupt bell bound this real run.
		runCtx, cancel := context.WithCancel(ctx)
		if h.Interrupted.Load() {
			cancel()
		}
		waiter := make(chan struct{})
		go func() {
			defer close(waiter)
			if s.registry().UntilFlag(runCtx, h.Interrupted.Load) == nil {
				cancel()
			}
		}()
		result := commandrun.Verify(runCtx, cwd, *command, loop.Limits.PerPhaseTimeoutSecs)
		cancel()
		<-waiter
		evidence := "verify command failed"
		if result.Success {
			evidence = "verify command exited 0"
		}
		setGoalCriterion(&evaluation, criterion.ID, result.Success, evidence)
		captures = append(captures, goalVerifyCapture{criterion.ID, *command, result})
	}
	for _, criterion := range loop.Definition.AcceptanceCriteria {
		found := false
		for _, old := range evaluation.Criteria {
			if old.ID == criterion.ID {
				found = true
				break
			}
		}
		if !found {
			evaluation.Criteria = append(evaluation.Criteria, EvalCriterion{ID: criterion.ID, Evidence: "not assessed"})
		}
	}
	ReconcileHuman(loop.Definition, loop.Ledger, &evaluation)
	allMet := len(evaluation.Criteria) > 0
	for _, criterion := range evaluation.Criteria {
		allMet = allMet && criterion.Met
	}
	if evaluation.Verdict == "achieved" && !allMet {
		evaluation.Verdict = "continue"
		evaluation.Rationale += " (coerced: verdict was 'achieved' but not all criteria met)"
	}
	return evaluation, captures
}
func (s *GoalService) assembleProof(ctx context.Context, loop GoalLoop, evaluation GoalLoopEvaluation, captures []goalVerifyCapture, cwd string) *string {
	pack, e := s.o.Proof.Gate(ctx, proof.WorkItemGoalLoop, loop.ID, loop.WorkspaceID, loop.Definition.Title, loop.CreatedBy)
	if e != nil {
		return nil
	}
	put := func(kind proof.ArtifactKind, title, content string, status proof.ArtifactStatus, metadata *orderedjson.Object) {
		_, _ = s.o.Proof.UpsertContentArtifact(ctx, pack, kind, title, content, status, metadata, "otto")
	}
	for _, capture := range captures {
		status := proof.ArtifactFailed
		if capture.Run.Success {
			status = proof.ArtifactPassed
		}
		metadata := orderedjson.New()
		metadata.Set("test_kind", "test")
		metadata.Set("criterion_id", capture.Criterion)
		metadata.Set("exit_code", capture.Run.ExitCode)
		metadata.Set("duration_ms", capture.Run.DurationMS)
		put(proof.ArtifactCommand, capture.Command, capture.Run.Output, status, metadata)
	}
	if loop.Config.Mode == "research" {
		if report, e := os.ReadFile(transcript.JoinPath(cwd, "findings.md")); e == nil && utf8.Valid(report) {
			put(proof.ArtifactSelfReview, "Research findings", string(report), proof.ArtifactInfo, orderedjson.New())
		}
	} else if diff, e := CaptureGoalWork(ctx, cwd, loop.BaseCommit); e == nil {
		stats := automationGitHost().ParseDiffStats([]byte(diff))
		metadata := orderedjson.New()
		metadata.Set("files_changed", stats.FilesChanged)
		metadata.Set("additions", stats.Added)
		metadata.Set("deletions", stats.Deleted)
		metadata.Set("includes_uncommitted", true)
		put(proof.ArtifactDiff, "Working tree diff", diff, proof.ArtifactInfo, metadata)
	}
	criteria := make([]string, len(evaluation.Criteria))
	unmet := 0
	for i, criterion := range evaluation.Criteria {
		mark := "x"
		if !criterion.Met {
			mark = " "
			unmet++
		}
		criteria[i] = fmt.Sprintf("- [%s] %s: %s", mark, criterion.ID, criterion.Evidence)
	}
	selfReview := "Feedback: " + evaluation.Feedback + "\n\nRationale: " + evaluation.Rationale + "\n\nCriteria:\n" + strings.Join(criteria, "\n")
	put(proof.ArtifactSelfReview, "Goal-loop self-review", selfReview, proof.ArtifactInfo, orderedjson.New())
	met := len(evaluation.Criteria) - unmet
	status := proof.ArtifactPassed
	if unmet != 0 {
		status = proof.ArtifactFailed
	}
	metadata := orderedjson.New()
	metadata.Set("met", met)
	metadata.Set("unmet", unmet)
	put(proof.ArtifactReview, "Acceptance criteria", fmt.Sprintf("%d of %d acceptance criteria met.", met, len(evaluation.Criteria)), status, metadata)
	derived, e := s.o.Proof.RecomputeAndEmit(ctx, pack.ID)
	if e != nil {
		return nil
	}
	result := string(derived.Status)
	return &result
}
