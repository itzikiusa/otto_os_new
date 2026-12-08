// Package skillevalscore wires eval signals to actual Proof evidence. It borrows
// repository lifetimes; its caller owns and joins admitted eval workers.
package skillevalscore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/keyedlocks"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/skillevalcore"
	"otto/internal/skillmodel"
	"otto/internal/skillscore"
	"otto/internal/state"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type Service struct {
	options Options
	gitHost GitHost
}

func New(o Options) (*Service, error) {
	gitHost := o.resolveGitHost()
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Evals == nil || !o.Evals.UsesStore(o.Store) || o.Proof == nil || !o.Proof.UsesEvents(o.Events) || !o.Proof.UsesStore(o.Store) || nilGitHost(gitHost) || !gitHost.UsesStore(o.Store) {
		return nil, errors.New("skill scoring requires actual selected state, evals, Proof, Git and event bus")
	}
	return &Service{options: o, gitHost: gitHost}, nil
}
func (s *Service) UsesStore(db *state.Store) bool {
	return s != nil && db != nil && s.options.Store == db
}
func (s *Service) UsesEvents(bus *events.Bus) bool {
	return s != nil && bus != nil && s.options.Events == bus
}

var updateLocks = keyedlocks.New[string]()

// UpdateGuard is shared by ratings, retry admission and score publication. Never
// retain it while an agent or validation command runs. Release is idempotent.
func UpdateGuard(ctx context.Context, id string) (func(), error) {
	g, e := updateLocks.Lock(ctx, id)
	if e != nil {
		return nil, e
	}
	return g.Close, nil
}
func defaultScore() skillmodel.EvalScore {
	return skillmodel.EvalScore{Weights: skillmodel.DefaultScoreWeights()}
}
func packTitle(eval skillmodel.SkillEval) string {
	task := []rune(eval.Task)
	if len(task) > 60 {
		task = task[:60]
	}
	return "eval: " + eval.SourceSkill + " · " + strings.TrimSpace(string(task))
}
func metadata(a proof.Artifact, key string) any {
	switch m := a.Metadata.(type) {
	case *orderedjson.Object:
		v, _ := m.Get(key)
		return v
	case map[string]any:
		return m[key]
	}
	return nil
}
func metaU32(a proof.Artifact, key string) uint32 {
	switch n := metadata(a, key).(type) {
	case json.Number:
		v, e := strconv.ParseUint(string(n), 10, 64)
		if e == nil {
			return uint32(v)
		}
	case uint64:
		return uint32(n)
	case uint:
		return uint32(n)
	case uint32:
		return n
	case int:
		if n >= 0 {
			return uint32(n)
		}
	case int64:
		if n >= 0 {
			return uint32(n)
		}
	}
	return 0
}
func arrayLen(value any) uint32 {
	switch v := value.(type) {
	case []any:
		return uint32(len(v))
	case []string:
		return uint32(len(v))
	}
	return 0
}
func canceledError() error { return core.Error{Kind: core.Conflict, Detail: "evaluation cancelled"} }

// cancellationContext polls the source AtomicBool at 20ms only while this owned
// score call is active. Stop joins the observer; no goroutine outlives its call.
func cancellationContext(parent context.Context, flag *atomic.Bool) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			if flag != nil && flag.Load() {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}
func (s *Service) ScoreIteration(ctx context.Context, eval skillmodel.SkillEval, iter skillmodel.EvalIteration, golden *skillmodel.GoldenTask, weights skillmodel.ScoreWeights, diffBase, testCmd, lintCmd *string, cancel *atomic.Bool) (skillmodel.EvalScore, string, error) {
	if cancel != nil && cancel.Load() {
		return skillmodel.EvalScore{}, "", canceledError()
	}
	if e := ctx.Err(); e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	call, stop := cancellationContext(ctx, cancel)
	defer stop()
	score, pack, e := s.scoreIteration(call, eval, iter, weights, diffBase, testCmd, lintCmd)
	if cancel != nil && cancel.Load() {
		return skillmodel.EvalScore{}, "", canceledError()
	}
	return score, pack, e
}
func (s *Service) scoreIteration(ctx context.Context, eval skillmodel.SkillEval, iter skillmodel.EvalIteration, weights skillmodel.ScoreWeights, diffBase, testCmd, lintCmd *string) (skillmodel.EvalScore, string, error) {
	if iter.WorktreePath == nil {
		return skillmodel.EvalScore{Weights: weights}, "", nil
	}
	cwd := *iter.WorktreePath
	pack, e := s.options.Proof.Gate(ctx, proof.WorkItemTask, iter.ID, eval.WorkspaceID, packTitle(eval), "otto")
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	// Lookup failure and absent registration are source best-effort boundaries.
	if id, e := s.gitHost.ResolveRepoForCWD(ctx, eval.WorkspaceID, cwd); e == nil && id != nil {
		_ = s.options.Proof.Repository().SetRepoLink(ctx, pack.ID, id, nil)
	}
	git, closeGit := s.gitHost.OpenRepoReader(ctx, cwd)
	if closeGit != nil {
		defer closeGit()
	}
	if git != nil {
		_, _ = s.options.Proof.AssembleDiffFrom(ctx, pack, git, diffBase)
	}
	arts, _ := s.options.Proof.Repository().ListArtifacts(ctx, pack.ID)
	var diff skillmodel.DiffScore
	for _, a := range arts {
		if a.Kind == proof.ArtifactDiff {
			diff = skillscore.DiffScore(metaU32(a, "files_changed"), metaU32(a, "additions"), metaU32(a, "deletions"), arrayLen(metadata(a, "risky_files")), proof.ComputeRisk([]proof.Artifact{a}))
			break
		}
	}
	tests, e := s.runCommandSignal(ctx, pack, git, testCmd, "test")
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	lint, e := s.runCommandSignal(ctx, pack, git, lintCmd, "lint")
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	release, e := UpdateGuard(ctx, eval.ID)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	defer release()
	iter, e = s.options.Evals.GetIteration(ctx, iter.ID)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	review, e := s.reviewSignal(ctx, pack, iter)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	human := skillscore.HumanScore(iter.HumanRating, iter.HumanNote, iter.HumanRater)
	if iter.HumanRating != nil {
		if e = s.approval(ctx, pack, *iter.HumanRating, iter.HumanNote, iter.HumanRater); e != nil {
			return skillmodel.EvalScore{}, "", e
		}
	}
	fresh, e := s.options.Proof.RecomputeAndEmit(ctx, pack.ID)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	score := skillmodel.EvalScore{Tests: tests, Lint: lint, Diff: diff, Review: review, Human: human, Weights: weights, ProofStatus: string(fresh.Status), DoneScore: fresh.DoneScore}
	score.Composite = skillscore.ComputeComposite(&score)
	var badge *float64
	if eval.Mode == "score_only" {
		badge = &score.Composite
	}
	if e = s.options.Evals.PublishIterScoring(ctx, eval.ID, iter.ID, score, pack.ID, badge, "Scoring complete"); e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	return score, pack.ID, nil
}
func (s *Service) runCommandSignal(ctx context.Context, p proof.Pack, g proof.GitRepoReader, cmd *string, hint string) (skillmodel.SignalScore, error) {
	if e := ctx.Err(); e != nil {
		return skillmodel.SignalScore{}, e
	}
	if cmd == nil || strings.TrimSpace(*cmd) == "" {
		return skillmodel.SignalScore{}, nil
	}
	status, e := s.options.Proof.RunCommandArtifactFrom(ctx, p, g, *cmd, &hint)
	if e != nil {
		return skillmodel.SignalScore{}, e
	}
	return skillscore.SignalFromCmd(true, status == proof.ArtifactPassed, fmt.Sprintf("`%s` → %s", *cmd, status)), nil
}
func (s *Service) approval(ctx context.Context, p proof.Pack, rating uint8, note, rater string) error {
	by := rater
	if by == "" {
		by = "otto"
	}
	_, e := s.options.Proof.UpsertContentArtifact(ctx, p, proof.ArtifactApproval, "Human rating", fmt.Sprintf("rating: %d/5\n%s", rating, note), proof.ArtifactPassed, map[string]any{"rating": rating}, by)
	return e
}
func (s *Service) reviewSignal(ctx context.Context, p proof.Pack, iter skillmodel.EvalIteration) (skillmodel.SignalScore, error) {
	if len(iter.Agents) == 0 {
		return skillmodel.SignalScore{}, nil
	}
	findings := []skillmodel.EvalFinding{}
	complete := true
	for _, a := range iter.Agents {
		findings = append(findings, a.Findings...)
		if a.Status != "done" {
			complete = false
		}
	}
	passed, score := skillevalcore.ScoreFindings(findings)
	passed = passed && complete
	if !complete {
		score = 0
	}
	status := proof.ArtifactFailed
	if passed {
		status = proof.ArtifactPassed
	}
	var body strings.Builder
	fmt.Fprintf(&body, "%d finding(s); all validators completed: %t\n", len(findings), complete)
	for _, f := range findings {
		fmt.Fprintf(&body, "- [%s] %s", f.Severity, f.Issue)
		if f.Location != nil {
			fmt.Fprintf(&body, " (%s)", *f.Location)
		}
		body.WriteByte('\n')
	}
	_, e := s.options.Proof.UpsertContentArtifact(ctx, p, proof.ArtifactReview, "Validator findings", body.String(), status, map[string]any{"findings": len(findings), "passed": passed}, "otto")
	if e != nil {
		return skillmodel.SignalScore{}, e
	}
	return skillscore.SignalScore(true, score, fmt.Sprintf("%d finding(s)", len(findings))), nil
}

// RescoreWithHuman is called under UpdateGuard by the rating owner. It never
// executes commands or publishes the caller's pending rating snapshot itself.
func (s *Service) RescoreWithHuman(ctx context.Context, eval skillmodel.SkillEval, iter skillmodel.EvalIteration, rating uint8, note, rater string) (skillmodel.EvalScore, string, error) {
	p, e := s.options.Proof.Gate(ctx, proof.WorkItemTask, iter.ID, eval.WorkspaceID, packTitle(eval), "otto")
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	if e = s.approval(ctx, p, rating, note, rater); e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	fresh, e := s.options.Proof.RecomputeAndEmit(ctx, p.ID)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	score := defaultScore()
	if iter.Scoring != nil {
		score = *iter.Scoring
	}
	score.Human = skillscore.HumanScore(&rating, note, rater)
	score.ProofStatus = string(fresh.Status)
	score.DoneScore = fresh.DoneScore
	score.Composite = skillscore.ComputeComposite(&score)
	return score, p.ID, nil
}
func (s *Service) RescoreValidation(ctx context.Context, eval skillmodel.SkillEval, iter skillmodel.EvalIteration, previous *skillmodel.EvalScore) (skillmodel.EvalScore, string, error) {
	if iter.ProofPackID == nil {
		return skillmodel.EvalScore{}, "", core.Error{Kind: core.Conflict, Detail: "iteration has no proof pack; run a new evaluation"}
	}
	id := *iter.ProofPackID
	p, e := s.options.Proof.Repository().GetPack(ctx, id)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	if p.WorkspaceID != eval.WorkspaceID || p.WorkItemID != iter.ID || p.WorkItemKind != proof.WorkItemTask {
		return skillmodel.EvalScore{}, "", core.Error{Kind: core.Conflict, Detail: "proof pack belongs to another iteration"}
	}
	score := defaultScore()
	if previous != nil {
		score = *previous
	}
	score.Review, e = s.reviewSignal(ctx, p, iter)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	score.Human = skillscore.HumanScore(iter.HumanRating, iter.HumanNote, iter.HumanRater)
	if iter.HumanRating != nil {
		if e = s.approval(ctx, p, *iter.HumanRating, iter.HumanNote, iter.HumanRater); e != nil {
			return skillmodel.EvalScore{}, "", e
		}
	}
	fresh, e := s.options.Proof.RecomputeAndEmit(ctx, id)
	if e != nil {
		return skillmodel.EvalScore{}, "", e
	}
	score.ProofStatus = string(fresh.Status)
	score.DoneScore = fresh.DoneScore
	score.Composite = skillscore.ComputeComposite(&score)
	return score, id, nil
}
func (s *Service) PublishValidationRetry(ctx context.Context, evalID, iterID string, previous *skillmodel.EvalScore) error {
	release, e := UpdateGuard(ctx, evalID)
	if e != nil {
		return e
	}
	defer release()
	eval, e := s.options.Evals.GetEval(ctx, evalID)
	if e != nil {
		return e
	}
	iter, e := s.options.Evals.GetIteration(ctx, iterID)
	if e != nil {
		return e
	}
	var mean *float64
	if len(iter.Agents) > 0 {
		v := 0.0
		for _, a := range iter.Agents {
			if a.Status == "done" {
				v += a.Score
			}
		}
		v /= float64(len(iter.Agents))
		mean = &v
	}
	score, p, e := s.RescoreValidation(ctx, eval, iter, previous)
	if e != nil {
		return e
	}
	if e = s.options.Evals.PublishIterScoring(ctx, evalID, iterID, score, p, mean, "Validation retry complete"); e != nil {
		return e
	}
	return s.options.Evals.SetIterStatus(ctx, iterID, "done", "validation retry complete")
}
