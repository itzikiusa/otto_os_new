package vaultdocs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/review"
	"otto/internal/transcript"
	"otto/internal/vault"
	"otto/internal/workspaces"
	"sync"
)

type reviewLoopKind uint8

const (
	reviewLoopClean reviewLoopKind = iota
	reviewLoopExhausted
	reviewLoopCancelled
	reviewLoopError
)

type reviewLoopResult struct {
	kind   reviewLoopKind
	detail string
}
type reviewTurnKind struct {
	role      string
	iteration uint8
	index     uint
}
type reviewTurnRequest struct {
	kind                                               reviewTurnKind
	existing                                           *string
	title, cwd, provider, prompt, resultPath, donePath string
	meta                                               json.RawMessage
}

// This is the source's narrow managed-turn boundary. Production always uses
// liveReviewRunner; controlled implementations exist only in private tests.
type reviewTurnRunner interface {
	runTurn(context.Context, reviewTurnRequest, func(string)) (agentrun.TurnResult, error)
	scan(context.Context, int64)
}
type liveReviewRunner struct {
	s         *Service
	workspace workspaces.Workspace
	user      identity.User
	vault     vault.VaultRec
}

func (r liveReviewRunner) runTurn(ctx context.Context, req reviewTurnRequest, onReady func(string)) (agentrun.TurnResult, error) {
	ctx, release, e := r.s.vaultTurnContext(ctx, r.workspace.ID, r.vault)
	if e != nil {
		return agentrun.TurnResult{}, e
	}
	defer release()
	return r.s.turns.RunOwnedSessionTurnWith(ctx, r.workspace, r.user, agentrun.TurnRequest{ExistingSessionID: req.existing, Title: req.title, CWD: req.cwd, Provider: req.provider, Meta: req.meta, Prompt: req.prompt, StuckAfter: agentrun.StuckIdle, OnReady: onReady}, agentrun.TurnOptions{DoneFile: &req.donePath, DoneFileValidator: ValidDoneMarker, KillOnStall: true})
}
func (r liveReviewRunner) scan(ctx context.Context, id int64) { _ = r.s.vault.Scan(ctx, id) }
func (s *Service) completeReviewOrFinish(ws workspaces.Workspace, user identity.User, v vault.VaultRec, runID, originalRequest, targetDir string, author writerSpec, authorSessionID *string, bundle *contextengine.StagedSkillPackages) {
	snapshot, ok := s.snapshot(runID)
	if !ok {
		return
	}
	if snapshot.Review.State == "skipped" {
		s.finishRun(runID, "done", nil)
		s.finalizeRun(context.Background(), runID)
		return
	}
	if authorSessionID == nil {
		s.withRun(runID, func(run *Run) { run.Review.State = "error"; run.Review.Outcome = runtimeText("error") })
		s.finishRun(runID, "error", runtimeText("final author session is unavailable for review revisions"))
		s.finalizeRun(context.Background(), runID)
		return
	}
	outcome := s.runReviewLoopWithRunner(liveReviewRunner{s, ws, user, v}, runID, v.ID, v.RootPath, originalRequest, targetDir, author, *authorSessionID, bundle)
	switch outcome.kind {
	case reviewLoopClean:
		s.finishRun(runID, "done", nil)
	case reviewLoopExhausted:
		s.finishRun(runID, "done_with_findings", nil)
	case reviewLoopCancelled:
		s.finishRun(runID, "cancelled", nil)
	case reviewLoopError:
		s.withRun(runID, func(run *Run) { run.Review.State = "error"; run.Review.Outcome = runtimeText("error") })
		s.finishRun(runID, "error", runtimeText(outcome.detail))
	}
	s.finalizeRun(context.Background(), runID)
}
func (s *Service) runReviewerSlot(runner reviewTurnRunner, runID string, vaultID int64, root, packageRoot, originalRequest, targetDir string, iteration uint8, reviewer Reviewer) {
	ctx := s.runContext(runID)
	cancel, retries := s.runControl(runID)
	index := reviewer.Index
	resultsPath := transcript.JoinPath(s.tempDir, fmt.Sprintf("otto-vaultdocs-review-%s-%d-%d.json", runID, iteration, index))
	if e := runtimeCreateArtifact(resultsPath); e != nil {
		s.withRun(runID, func(r *Run) {
			landReviewerState(r, iteration, index, agentrun.SlotState{Kind: agentrun.SlotFailed, Error: runtimeArtifactError("create reviewer output", e)})
		})
		s.persist(runID)
		retries.Close(reviewerRetryKey(iteration, index))
		return
	}
	defer os.Remove(resultsPath)
	packagePath := transcript.JoinPath(packageRoot, "skills", reviewer.Skill, "SKILL.md")
	prompt := BuildReviewerPrompt(originalRequest, vaultID, targetDir, iteration, reviewer.Skill, reviewer.Focus, packagePath, resultsPath)
	meta := map[string]any{"source": "vault-docs-review", "vault_id": vaultID, "run_id": runID, "iteration": iteration, "reviewer_index": index}
	if reviewer.Model != nil {
		meta["model"] = *reviewer.Model
	}
	if dirs := review.ReviewSkillsExtraDirs(reviewer.Provider, &packageRoot); dirs != nil {
		meta["extra_dirs"] = dirs
	}
	raw, _ := orderedjson.Marshal(meta)
	ctl := agentrun.NewSlotControl(retries, cancel.Load, MaxUserRetries, func(_ agentrun.Slot, state agentrun.SlotState) {
		s.withRun(runID, func(r *Run) { landReviewerState(r, iteration, index, state) })
		s.persist(runID)
	})
	ctl.Wait = agentrun.RetryUntilCancelled
	ctl.Key = func(agentrun.Slot) uint { return reviewerRetryKey(iteration, index) }
	agentrun.Attempts(ctx, agentrun.Slot{Kind: agentrun.ReviewerSlot, Index: index}, ctl, func(ctx context.Context) (struct{}, error) {
		if e := os.WriteFile(resultsPath, nil, 0600); e != nil {
			return struct{}{}, runtimeArtifactError("write reviewer output", e)
		}
		donePath := s.newDonePath()
		defer os.Remove(donePath)
		req := reviewTurnRequest{kind: reviewTurnKind{role: "reviewer", iteration: iteration, index: index}, title: fmt.Sprintf("Vault docs: review %d.%d", iteration, index+1), cwd: root, provider: reviewer.Provider, meta: raw, prompt: prompt + DoneMarkerPrompt(donePath), resultPath: resultsPath, donePath: donePath}
		result, e := runner.runTurn(ctx, req, func(sid string) {
			s.withRun(runID, func(run *Run) {
				updateReviewerState(run, iteration, index, func(r *Reviewer) { r.State, r.SessionID, r.Error = "running", &sid, nil })
			})
			s.persist(runID)
		})
		if e != nil {
			return struct{}{}, e
		}
		content, e := os.ReadFile(resultsPath)
		if e != nil {
			return struct{}{}, runtimeArtifactError("read reviewer output", e)
		}
		findings, e := ParseReviewFindings(string(content))
		if e != nil {
			return struct{}{}, e
		}
		s.withRun(runID, func(run *Run) {
			updateReviewerState(run, iteration, index, func(r *Reviewer) { r.SessionID, r.Findings, r.Error = &result.SessionID, findings, nil })
		})
		return struct{}{}, nil
	})
}
func (s *Service) runRevisionTurn(runner reviewTurnRunner, runID string, vaultID int64, root string, iteration uint8, author writerSpec, authorSessionID, prompt, resultPath string) ([]string, error) {
	ctx := s.runContext(runID)
	cancel, retries := s.runControl(runID)
	if e := runtimeCreateArtifact(resultPath); e != nil {
		return nil, runtimeArtifactError("create revision output", e)
	}
	defer os.Remove(resultPath)
	ctl := agentrun.NewSlotControl(retries, cancel.Load, MaxUserRetries, func(_ agentrun.Slot, state agentrun.SlotState) {
		if state.Kind == agentrun.SlotRetrying || state.Kind == agentrun.SlotFailed {
			s.withRun(runID, func(r *Run) { landRevisionState(r, iteration, state) })
			s.persist(runID)
		}
	})
	ctl.Wait = agentrun.RetryUntilCancelled
	ctl.Key = func(agentrun.Slot) uint { return revisionRetryKey(iteration) }
	paths, failure := agentrun.Attempts(ctx, agentrun.Slot{Kind: agentrun.SummarizerSlot}, ctl, func(ctx context.Context) ([]string, error) {
		if e := os.WriteFile(resultPath, nil, 0600); e != nil {
			return nil, runtimeArtifactError("write revision output", e)
		}
		donePath := s.newDonePath()
		defer os.Remove(donePath)
		meta := map[string]any{"source": "vault-docs", "vault_id": vaultID, "run_id": runID, "iteration": iteration, "role": "revision"}
		if author.model != nil {
			meta["model"] = *author.model
		}
		raw, _ := orderedjson.Marshal(meta)
		req := reviewTurnRequest{kind: reviewTurnKind{role: "revision", iteration: iteration}, existing: &authorSessionID, title: fmt.Sprintf("Vault docs: revision %d", iteration), cwd: root, provider: author.provider, meta: raw, prompt: prompt + DoneMarkerPrompt(donePath), resultPath: resultPath, donePath: donePath}
		_, e := runner.runTurn(ctx, req, func(sid string) {
			s.withRun(runID, func(run *Run) {
				if len(run.Review.Rounds) > 0 {
					r := &run.Review.Rounds[len(run.Review.Rounds)-1]
					r.Revision.State, r.Revision.SessionID, r.Revision.Error = "running", &sid, nil
				}
			})
			s.persist(runID)
		})
		if e != nil {
			return nil, e
		}
		content, e := os.ReadFile(resultPath)
		if e != nil {
			return nil, runtimeArtifactError("read revision output", e)
		}
		paths, ok := ParseResults(string(content))
		if !ok {
			return nil, errors.New("revision output must contain {\"written\": [...]}")
		}
		return paths, nil
	})
	if failure != nil {
		if failure.Cancelled {
			return nil, errors.New("cancelled")
		}
		return nil, failure.Err
	}
	return paths, nil
}
func (s *Service) runReviewLoopWithRunner(runner reviewTurnRunner, runID string, vaultID int64, vaultRoot, originalRequest, targetDir string, author writerSpec, authorSessionID string, bundle *contextengine.StagedSkillPackages) reviewLoopResult {
	ctx := s.runContext(runID)
	cancel, _ := s.runControl(runID)
	snapshot, ok := s.snapshot(runID)
	if !ok {
		return reviewLoopResult{reviewLoopError, "review run disappeared"}
	}
	configured, maxIterations := snapshot.Review.Reviewers, snapshot.Review.MaxIterations
	if bundle == nil {
		return reviewLoopResult{reviewLoopError, "review skill packages could not be staged"}
	}
	for _, reviewer := range configured {
		if _, ok := bundle.Files[reviewer.Skill]; !ok {
			return reviewLoopResult{reviewLoopError, fmt.Sprintf("review skill package '%s' could not be staged", reviewer.Skill)}
		}
	}
	for n := 1; n <= int(maxIterations); n++ {
		iteration := uint8(n)
		if cancel.Load() || ctx.Err() != nil {
			return reviewLoopResult{kind: reviewLoopCancelled}
		}
		round := FreshReviewRound(iteration, configured)
		s.withRun(runID, func(run *Run) {
			run.State, run.Review.State, run.Review.CurrentIteration = "reviewing", "reviewing", iteration
			run.Review.Rounds = append(run.Review.Rounds, round)
		})
		s.persist(runID)
		var joined sync.WaitGroup
		for _, reviewer := range configured {
			joined.Add(1)
			go func(reviewer Reviewer) {
				defer joined.Done()
				defer func() {
					if p := recover(); p != nil {
						s.logger.Warn("vault_docs: reviewer task panicked", "run", runID, "iteration", iteration, "reviewer", reviewer.Index, "panic", p)
					}
				}()
				s.runReviewerSlot(runner, runID, vaultID, vaultRoot, bundle.Root, originalRequest, targetDir, iteration, reviewer)
			}(reviewer)
		}
		joined.Wait()
		if cancel.Load() || ctx.Err() != nil {
			return reviewLoopResult{kind: reviewLoopCancelled}
		}
		current, exists := s.snapshot(runID)
		reviewers := []Reviewer{}
		if exists && len(current.Review.Rounds) > 0 {
			reviewers = current.Review.Rounds[len(current.Review.Rounds)-1].Reviewers
		}
		switch ReviewRoundOutcomeFor(reviewers, iteration, maxIterations) {
		case ReviewClean:
			s.withRun(runID, func(run *Run) {
				run.Review.State, run.Review.Outcome = "clean", runtimeText("clean")
				if len(run.Review.Rounds) > 0 {
					run.Review.Rounds[len(run.Review.Rounds)-1].State = "clean"
				}
			})
			s.persist(runID)
			return reviewLoopResult{kind: reviewLoopClean}
		case ReviewExhausted:
			s.withRun(runID, func(run *Run) {
				run.Review.State, run.Review.Outcome = "exhausted", runtimeText("findings_remain")
				if len(run.Review.Rounds) > 0 {
					run.Review.Rounds[len(run.Review.Rounds)-1].State = "exhausted"
				}
			})
			s.persist(runID)
			return reviewLoopResult{kind: reviewLoopExhausted}
		case ReviewError:
			detail := "one or more reviewers failed"
			for _, r := range reviewers {
				if r.Error != nil {
					detail = *r.Error
					break
				}
			}
			s.withRun(runID, func(run *Run) {
				run.Review.State, run.Review.Outcome = "error", runtimeText("error")
				if len(run.Review.Rounds) > 0 {
					run.Review.Rounds[len(run.Review.Rounds)-1].State = "error"
				}
			})
			s.persist(runID)
			return reviewLoopResult{reviewLoopError, fmt.Sprintf("review round %d: %s", iteration, detail)}
		}
		findings := []Finding{}
		for _, r := range reviewers {
			findings = append(findings, r.Findings...)
		}
		revisionPath := transcript.JoinPath(s.tempDir, fmt.Sprintf("otto-vaultdocs-revision-%s-%d.json", runID, iteration))
		prompt := BuildRevisionPrompt(originalRequest, vaultID, targetDir, iteration, findings, revisionPath)
		s.withRun(runID, func(run *Run) {
			run.State, run.Review.State = "revising", "revising"
			if len(run.Review.Rounds) > 0 {
				r := &run.Review.Rounds[len(run.Review.Rounds)-1]
				r.State = "revising"
				r.Revision = Revision{State: "pending", SessionID: runtimeText(authorSessionID), ChangedPaths: []string{}}
			}
		})
		s.persist(runID)
		paths, e := s.runRevisionTurn(runner, runID, vaultID, vaultRoot, iteration, author, authorSessionID, prompt, revisionPath)
		if cancel.Load() || ctx.Err() != nil {
			return reviewLoopResult{kind: reviewLoopCancelled}
		}
		if e != nil {
			s.withRun(runID, func(run *Run) {
				run.Review.State, run.Review.Outcome = "error", runtimeText("error")
				if len(run.Review.Rounds) > 0 {
					r := &run.Review.Rounds[len(run.Review.Rounds)-1]
					r.State, r.Revision.State, r.Revision.Error = "error", "error", runtimeErrorString(e)
				}
			})
			s.persist(runID)
			return reviewLoopResult{reviewLoopError, fmt.Sprintf("review round %d revision failed: %s", iteration, e)}
		}
		runner.scan(ctx, vaultID)
		s.withRun(runID, func(run *Run) {
			if len(run.Review.Rounds) > 0 {
				r := &run.Review.Rounds[len(run.Review.Rounds)-1]
				r.State, r.Revision.State, r.Revision.ChangedPaths, r.Revision.Error = "revised", "done", paths, nil
			}
			for _, path := range paths {
				found := false
				for _, old := range run.Written {
					if old == path {
						found = true
						break
					}
				}
				if !found {
					run.Written = append(run.Written, path)
				}
			}
		})
		s.persist(runID)
	}
	return reviewLoopResult{kind: reviewLoopExhausted}
}
