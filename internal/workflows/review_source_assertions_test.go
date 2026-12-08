package workflows

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"testing"
)

func TestSourceWorkflowReviewGateOriginalAssertions(t *testing.T) {
	assert := func(t *testing.T, ok bool, v any) {
		t.Helper()
		if !ok {
			t.Fatal(v)
		}
	}
	target := func(score int64, passed bool, repo string) *orderedjson.Object {
		reason := "below threshold"
		if passed {
			reason = "passed"
		}
		return objectValue(encodeRaw(map[string]any{"score": score, "passed": passed, "repo_id": repo, "worktree": "/wt/" + repo, "base": "main", "reason": reason}))
	}
	field := func(o *orderedjson.Object, k string) any { v, _ := o.Get(k); return v }
	number := func(o *orderedjson.Object, k string) int64 { n, _ := reviewI64(field(o, k)); return n }
	t.Run("three_bugs_score_forty_and_scoring_overrides_apply", func(t *testing.T) {
		w := ReviewScoreWeights{20, 5, 5}
		assert(t, ReviewScore(3, 0, 0, w, false) == 40, w)
		assert(t, ReviewScore(0, 2, 1, w, false) == 85, w)
		assert(t, ReviewScore(9, 0, 0, w, false) == 0, w)
		assert(t, ReviewScore(1, 4, 4, ReviewScoreWeights{50, 0, 0}, false) == 50, w)
	})
	t.Run("the_goals_grade_is_averaged_into_the_review_score", func(t *testing.T) {
		a, b, c := int64(100), int64(0), int64(80)
		assert(t, ReviewBlendedScore(40, &a) == 70, a)
		assert(t, ReviewBlendedScore(90, nil) == 90, nil)
		assert(t, ReviewBlendedScore(0, &b) == 0, b)
		assert(t, ReviewBlendedScore(81, &c) == 80, c)
	})
	t.Run("scoring_params_override_the_weights_and_bad_values_keep_the_defaults", func(t *testing.T) {
		assert(t, ReviewWeights(json.RawMessage(`{"scoring":{"bug":10,"warn":5,"info":1}}`)) == (ReviewScoreWeights{10, 5, 1}), nil)
		assert(t, ReviewWeights(json.RawMessage(`{}`)) == (ReviewScoreWeights{20, 5, 5}), nil)
		assert(t, ReviewWeights(json.RawMessage(`{"scoring":{"bug":"x"}}`)) == (ReviewScoreWeights{20, 5, 5}), nil)
		assert(t, ReviewWeights(json.RawMessage(`{"scoring":{"warn":0}}`)) == (ReviewScoreWeights{20, 0, 5}), nil)
	})
	t.Run("an_empty_diff_scores_zero_not_a_clean_hundred", func(t *testing.T) { assert(t, ReviewScore(0, 0, 0, ReviewScoreWeights{20, 5, 5}, true) == 0, nil) })
	t.Run("a_score_at_the_threshold_passes_and_one_below_fails", func(t *testing.T) {
		at := ReviewVerdictFor("done", true, false, 80, 80, "main")
		assert(t, at.Passed && at.Complete, at)
		assert(t, at.Reason == "passed", at)
		below := ReviewVerdictFor("done", true, false, 79, 80, "main")
		assert(t, !below.Passed, below)
		assert(t, below.Reason == "below threshold (79 < 80)", below)
	})
	t.Run("an_incomplete_review_never_reads_as_below_threshold", func(t *testing.T) {
		err := ReviewVerdictFor("error", true, false, 100, 80, "main")
		assert(t, !err.Passed && !err.Complete, err)
		assert(t, err.Reason == "review did not complete (status: error)", err)
		partial := ReviewVerdictFor("done", false, false, 100, 80, "main")
		assert(t, !partial.Passed, partial)
		assert(t, partial.Reason == "review coverage incomplete or summary fallback not allowed", partial)
		empty := ReviewVerdictFor("done", true, true, 100, 80, "develop")
		assert(t, !empty.Passed, empty)
		assert(t, empty.Reason == "empty diff vs develop — nothing was reviewed", empty)
	})
	t.Run("the_worst_score_wins_and_one_failing_repo_fails_all", func(t *testing.T) {
		out, passed := ReviewAggregateOutputs([]*orderedjson.Object{target(95, true, "a"), target(60, false, "b"), target(90, true, "c")}, 3)
		assert(t, !passed, out)
		assert(t, number(out, "score") == 60, out)
		assert(t, field(out, "passed") == false, out)
		assert(t, field(out, "repo_id") == "a", out)
		assert(t, len(field(out, "repos").([]any)) == 3, out)
		assert(t, len(field(out, "reviews").([]any)) == 3, out)
		all, passed := ReviewAggregateOutputs([]*orderedjson.Object{target(95, true, "a"), target(85, true, "b")}, 2)
		assert(t, passed, all)
		assert(t, number(all, "score") == 85, all)
	})
	t.Run("fewer_outputs_than_targets_fails_the_union", func(t *testing.T) {
		out, passed := ReviewAggregateOutputs([]*orderedjson.Object{target(100, true, "a"), target(100, true, "b")}, 3)
		assert(t, !passed, out)
		assert(t, field(out, "passed") == false, out)
	})
	t.Run("a_single_target_keeps_its_own_verdict", func(t *testing.T) {
		out, passed := ReviewAggregateOutputs([]*orderedjson.Object{target(70, false, "a")}, 1)
		assert(t, !passed, out)
		_, exists := out.Get("reviews")
		assert(t, !exists, out)
		assert(t, number(out, "score") == 70, out)
	})
	t.Run("goals_reply_skips_a_decoy_object_before_the_real_one", func(t *testing.T) {
		score, detail := ReviewGoalsFromReply(`package.json says {"name":"svc","version":"1.0.0"}; result: {"goals":[{"goal":"g","met":false,"score":10}],"score":10}`, 95)
		assert(t, score == 10, score)
		assert(t, reviewObjectGet(detail.([]any)[0], "goal") == "g", detail)
	})
	t.Run("goals_reply_without_a_score_is_flagged_not_silently_ignored", func(t *testing.T) {
		score, detail := ReviewGoalsFromReply("no json here", 95)
		assert(t, score == 95, score)
		raw, _ := orderedjson.Marshal(detail)
		assert(t, string(raw) == `[{"note":"goals eval reply not parseable"}]`, string(raw))
		score, detail = ReviewGoalsFromReply(`{"goals":[{"goal":"g","met":true}]}`, 95)
		assert(t, score == 95, score)
		assert(t, len(detail.([]any)) == 2, detail)
		assert(t, reviewObjectGet(detail.([]any)[1], "note") == "goals eval reply had no overall score", detail)
		score, _ = ReviewGoalsFromReply("```json\n{\"goals\":[],\"score\":140}\n```", 50)
		assert(t, score == 100, score)
	})
}
