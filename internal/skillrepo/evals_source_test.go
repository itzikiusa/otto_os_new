package skillrepo

import (
	"context"
	"math"
	"otto/internal/orderedjson"
	sm "otto/internal/skillmodel"
	"sort"
	"sync"
	"testing"
)

func evalAgent(validation, status string) sm.EvalValidationState {
	return sm.EvalValidationState{Validation: validation, Name: validation, Provider: "claude", Status: status, Findings: []sm.EvalFinding{}}
}
func evalScoreDefault() sm.EvalScore {
	return sm.EvalScore{Weights: sm.ScoreWeights{Tests: .35, Lint: .1, Diff: .15, Review: .25, Human: .15}}
}
func evalCreate(t *testing.T, r *EvalsRepo, ws, skill, task, cli string, n uint32) sm.SkillEval {
	t.Helper()
	v, e := r.CreateEval(context.Background(), ws, skill, task, cli, n, orderedjson.New())
	evalMust(t, e)
	return v
}
func evalIteration(t *testing.T, r *EvalsRepo, id string, agents []sm.EvalValidationState) sm.EvalIteration {
	t.Helper()
	v, e := r.AddIteration(context.Background(), id, 1, nil, "skill", "body", "fixture", agents)
	evalMust(t, e)
	return v
}
func TestSourceSkillEvals(t *testing.T) {
	ctx := context.Background()
	t.Run("cancel_never_overwrites_a_settled_eval", func(t *testing.T) {
		r := NewEvals(evalPrivateStore(t))
		v := evalCreate(t, r, "ws", "skill", "task", "fixture", 1)
		evalMust(t, r.SetStatus(ctx, v.ID, sm.EvalDone, nil))
		ok, e := r.CancelRunning(ctx, v.ID, "stop")
		evalMust(t, e)
		evalPredicate(t, 856, !ok)
		v, e = r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 857, v.Status == sm.EvalDone)
		evalMust(t, r.SetStatus(ctx, v.ID, sm.EvalRunning, nil))
		ok, e = r.CancelRunning(ctx, v.ID, "stop")
		evalMust(t, e)
		evalPredicate(t, 864, ok)
		v, e = r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 865, v.Status == sm.EvalCancelled)
	})
	t.Run("score_publication_and_rating_admission_roll_back_on_headline_failure", func(t *testing.T) {
		store := evalPrivateStore(t)
		r := NewEvals(store)
		v := evalCreate(t, r, "ws", "skill", "task", "fixture", 1)
		it := evalIteration(t, r, v.ID, nil)
		old := evalScoreDefault()
		old.Composite = 100
		old.ProofStatus = "passed"
		old.Human = sm.HumanScore{Rating: evalPtr(uint8(5)), Note: "old", Rater: "editor", Score: 100}
		evalMust(t, r.PublishIterScoring(ctx, v.ID, it.ID, old, "pack", evalPtr(100.0), "original"))
		evalMust(t, r.SetIterHuman(ctx, it.ID, 5, "old", "editor"))
		_, e := store.Writer.Exec(`CREATE TRIGGER reject_headline BEFORE UPDATE ON skill_evals BEGIN SELECT RAISE(ABORT,'headline unavailable');END`)
		evalMust(t, e)
		next := old
		next.Composite = 20
		next.Human = sm.HumanScore{Rating: evalPtr(uint8(1)), Note: "new", Rater: "editor", Score: 20}
		e = r.PublishIterScoring(ctx, v.ID, it.ID, next, "new-pack", evalPtr(20.0), "replacement")
		evalPredicate(t, 906, e != nil)
		got, e := r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 918, got.CompositeScore != nil && *got.CompositeScore == 100)
		evalPredicate(t, 919, got.BestScore != nil && *got.BestScore == 100)
		evalPredicate(t, 920, got.Iterations[0].Score == 100)
		evalPredicate(t, 921, got.Iterations[0].ProofPackID != nil && *got.Iterations[0].ProofPackID == "pack")
		evalPredicate(t, 922, got.Iterations[0].Scoring.Composite == 100)
		next.ProofStatus = "pending"
		e = r.BeginHumanRating(ctx, v.ID, it.ID, next)
		evalPredicate(t, 927, e != nil)
		got, e = r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 932, got.Iterations[0].HumanRating != nil && *got.Iterations[0].HumanRating == 5)
		evalPredicate(t, 933, got.Iterations[0].HumanNote == "old")
		evalPredicate(t, 934, got.Iterations[0].Scoring.ProofStatus == "passed")
		evalPredicate(t, 938, got.BestScore != nil && *got.BestScore == 100)
	})
	t.Run("interrupted_validation_retry_preserves_original_command_signals", func(t *testing.T) {
		store := evalPrivateStore(t)
		r := NewEvals(store)
		v := evalCreate(t, r, "ws", "skill", "task", "fixture", 1)
		it := evalIteration(t, r, v.ID, []sm.EvalValidationState{evalAgent("validation", "done")})
		previous := evalScoreDefault()
		previous.ProofStatus = "failed"
		previous.Tests = sm.SignalScore{Ran: true, Score: 0, Detail: "original failed test command"}
		evalMust(t, r.SetIterScoring(ctx, it.ID, previous, evalPtr("pack")))
		evalMust(t, r.SetStatus(ctx, v.ID, sm.EvalDone, nil))
		pending := evalAgent("validation", "pending")
		ok, e := r.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
		evalMust(t, e)
		evalPredicate(t, 981, ok)
		restarted := NewEvals(store)
		_, e = restarted.FailRunning(ctx, "daemon restarted")
		evalMust(t, e)
		ok, e = restarted.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
		evalMust(t, e)
		evalPredicate(t, 989, ok)
		it, e = restarted.GetIteration(ctx, it.ID)
		evalMust(t, e)
		if it.Scoring == nil {
			t.Fatal("retry admission lost persisted command evidence")
		}
		evalPredicate(t, 997, it.Scoring.Tests.Ran)
		evalPredicate(t, 998, it.Scoring.Tests.Score == 0)
		evalPredicate(t, 999, it.Scoring.Tests.Detail == "original failed test command")
		evalPredicate(t, 1000, it.Scoring.ProofStatus == "pending")
	})
	t.Run("retry_invalidates_scores_and_completion_cannot_overwrite_cancellation", func(t *testing.T) {
		r := NewEvals(evalPrivateStore(t))
		v := evalCreate(t, r, "ws", "skill", "task", "fixture", 1)
		it := evalIteration(t, r, v.ID, []sm.EvalValidationState{evalAgent("validation", "done")})
		score := evalScoreDefault()
		score.Composite = 99
		score.ProofStatus = "passed"
		evalMust(t, r.SetIterScoring(ctx, it.ID, score, evalPtr("proof")))
		evalMust(t, r.SetEvalComposite(ctx, v.ID, 99))
		evalMust(t, r.SetSummary(ctx, v.ID, "passed", evalPtr(uint32(1)), evalPtr(99.0)))
		evalMust(t, r.SetStatus(ctx, v.ID, sm.EvalDone, nil))
		pending := evalAgent("validation", "pending")
		var wg sync.WaitGroup
		answers := make(chan bool, 2)
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, e := r.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
				if e != nil {
					t.Error(e)
				}
				answers <- ok
			}()
		}
		wg.Wait()
		close(answers)
		wins := 0
		for ok := range answers {
			if ok {
				wins++
			}
		}
		evalPredicate(t, 1050, wins == 1)
		got, e := r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 1052, got.CompositeScore == nil)
		evalPredicate(t, 1053, got.BestScore == nil)
		evalPredicate(t, 1054, got.Iterations[0].Scoring.ProofStatus == "pending")
		evalPredicate(t, 1058, got.Status == sm.EvalRunning)
		evalMust(t, r.SetStatus(ctx, v.ID, sm.EvalCancelled, nil))
		ok, e := r.FinishRunning(ctx, v.ID, sm.EvalDone, nil)
		evalMust(t, e)
		evalPredicate(t, 1062, !ok)
		ok, e = r.BeginValidationRetry(ctx, v.ID, it.ID, 0, pending)
		evalMust(t, e)
		evalPredicate(t, 1066, !ok)
		got, e = r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 1070, got.Status == sm.EvalCancelled)
	})
	t.Run("run_iteration_round_trip_and_atomic_agent_update", func(t *testing.T) {
		r := NewEvals(evalPrivateStore(t))
		v := evalCreate(t, r, "ws1", "golang-feature", "add X", "claude", 2)
		evalPredicate(t, 1120, v.Status == sm.EvalRunning)
		evalPredicate(t, 1121, len(v.Iterations) == 0)
		it, e := r.AddIteration(ctx, v.ID, 1, nil, "golang-feature-run-ab-iter1", "---\nname: x\n---\nbody", "claude", []sm.EvalValidationState{evalAgent("logs", "pending"), evalAgent("docs", "pending")})
		evalMust(t, e)
		evalPredicate(t, 1135, it.Iter == 1)
		evalPredicate(t, 1136, len(it.Agents) == 2)
		a0 := evalAgent("logs", "done")
		a0.SessionID = evalPtr("s0")
		a0.Passed = true
		a0.Score = 90
		a0.Findings = []sm.EvalFinding{{Severity: "warn", Issue: "missing context in log", Suggestion: "use logger.InfoF(ctx, ...)", Location: evalPtr("main.go:10")}}
		evalMust(t, r.SetIterAgentAt(ctx, it.ID, 0, a0))
		a1 := evalAgent("docs", "running")
		a1.SessionID = evalPtr("s1")
		evalMust(t, r.SetIterAgentAt(ctx, it.ID, 1, a1))
		evalMust(t, r.SetIterAgentAt(ctx, it.ID, 0, a0))
		evalMust(t, r.SetIterScore(ctx, it.ID, 85.5))
		evalMust(t, r.SetIterStatus(ctx, it.ID, "done", "scored 85.5"))
		evalMust(t, r.SetSummary(ctx, v.ID, "best is iter 1", evalPtr(uint32(1)), evalPtr(85.5)))
		got, e := r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 1166, len(got.Iterations) == 1)
		it = got.Iterations[0]
		evalPredicate(t, 1168, len(it.Agents) == 2)
		evalPredicate(t, 1169, it.Agents[0].Status == "done")
		evalPredicate(t, 1170, it.Agents[0].SessionID != nil && *it.Agents[0].SessionID == "s0")
		evalPredicate(t, 1171, len(it.Agents[0].Findings) == 1)
		evalPredicate(t, 1172, it.Agents[0].Findings[0].Suggestion == "use logger.InfoF(ctx, ...)")
		evalPredicate(t, 1176, it.Agents[1].Status == "running")
		evalPredicate(t, 1177, it.Score == 85.5)
		evalPredicate(t, 1178, got.BestIteration != nil && *got.BestIteration == 1)
		rows, e := r.ListForWorkspace(ctx, "ws1")
		evalMust(t, e)
		evalPredicate(t, 1181, len(rows) == 1)
		evalPredicate(t, 1182, len(rows[0].Iterations) == 1)
	})
	t.Run("summaries_page_by_keyset_and_filter_by_skill", func(t *testing.T) {
		r := NewEvals(evalPrivateStore(t))
		var ids []string
		for i := 0; i < 5; i++ {
			skill := "odd"
			if i%2 == 0 {
				skill = "even"
			}
			v := evalCreate(t, r, "ws1", skill, "t", "claude", 1)
			_, e := r.AddIteration(ctx, v.ID, 1, nil, "b", "s", "claude", nil)
			evalMust(t, e)
			ids = append(ids, v.ID)
		}
		evalCreate(t, r, "ws2", "even", "t", "claude", 1)
		p1, e := r.ListSummaries(ctx, "ws1", nil, 2, nil)
		evalMust(t, e)
		evalPredicate(t, 1215, len(p1.Items) == 2)
		evalPredicate(t, 1216, p1.Items[0].IterationCount == 1)
		p2, e := r.ListSummaries(ctx, "ws1", nil, 2, p1.NextCursor)
		evalMust(t, e)
		p3, e := r.ListSummaries(ctx, "ws1", nil, 2, p2.NextCursor)
		evalMust(t, e)
		evalPredicate(t, 1225, len(p3.Items) == 1)
		evalPredicate(t, 1226, p3.NextCursor == nil)
		var seen []string
		for _, page := range []sm.SkillEvalSummaryPage{p1, p2, p3} {
			for _, v := range page.Items {
				seen = append(seen, v.ID)
			}
		}
		sort.Strings(seen)
		sort.Strings(ids)
		equal := len(seen) == len(ids)
		for i := range seen {
			if !equal || seen[i] != ids[i] {
				equal = false
				break
			}
		}
		evalPredicate(t, 1235, equal)
		even, e := r.ListSummaries(ctx, "ws1", evalPtr("even"), 50, nil)
		evalMust(t, e)
		evalPredicate(t, 1241, len(even.Items) == 3)
		allEven := true
		for _, v := range even.Items {
			allEven = allEven && v.SourceSkill == "even"
		}
		evalPredicate(t, 1242, allEven)
	})
	t.Run("scoring_human_and_matrix_dims_round_trip", func(t *testing.T) {
		r := NewEvals(evalPrivateStore(t))
		dims := [3]string{"claude", "golang-feature", "task-A"}
		v, e := r.CreateEvalEx(ctx, "ws1", "golang-feature", "add X", "claude", 1, orderedjson.New(), "score_only", evalPtr("gt1"), evalPtr("mx1"), &dims)
		evalMust(t, e)
		evalPredicate(t, 1265, v.Mode == "score_only")
		evalPredicate(t, 1266, v.GoldenTaskID != nil && *v.GoldenTaskID == "gt1")
		evalPredicate(t, 1267, v.MatrixID != nil && *v.MatrixID == "mx1")
		evalPredicate(t, 1268, v.DimProvider != nil && *v.DimProvider == "claude")
		it, e := r.AddIteration(ctx, v.ID, 1, nil, "x", "body", "claude", nil)
		evalMust(t, e)
		score := evalScoreDefault()
		score.Tests.Ran = true
		score.Tests.Score = 100
		score.Composite = 92.5
		score.ProofStatus = "passed"
		score.DoneScore = 88
		evalMust(t, r.SetIterScoring(ctx, it.ID, score, evalPtr("pp1")))
		evalMust(t, r.SetIterHuman(ctx, it.ID, 4, "looks good", "root"))
		evalMust(t, r.SetEvalComposite(ctx, v.ID, 92.5))
		evalMust(t, r.SetPromoted(ctx, v.ID, "root"))
		got, e := r.GetEval(ctx, v.ID)
		evalMust(t, e)
		evalPredicate(t, 1291, got.CompositeScore != nil && *got.CompositeScore == 92.5)
		evalPredicate(t, 1292, got.Promoted)
		evalPredicate(t, 1293, got.PromotedBy != nil && *got.PromotedBy == "root")
		it = got.Iterations[0]
		if it.Scoring == nil {
			t.Fatal("scoring persisted")
		}
		evalPredicate(t, 1296, it.Scoring.ProofStatus == "passed")
		evalPredicate(t, 1297, it.Scoring.DoneScore == 88)
		evalPredicate(t, 1298, math.Abs(it.Scoring.Composite-92.5) < 1e-9)
		evalPredicate(t, 1299, it.ProofPackID != nil && *it.ProofPackID == "pp1")
		evalPredicate(t, 1300, it.HumanRating != nil && *it.HumanRating == 4)
		evalPredicate(t, 1301, it.HumanNote == "looks good")
		cells, e := r.ListForMatrix(ctx, "mx1")
		evalMust(t, e)
		evalPredicate(t, 1305, len(cells) == 1)
		evalPredicate(t, 1306, cells[0].ID == v.ID)
	})
}
