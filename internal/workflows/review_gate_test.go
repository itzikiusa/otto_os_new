package workflows

import (
	"encoding/json"
	"otto/internal/orderedjson"
	"testing"
)

func TestWorkflowReviewSourceGate(t *testing.T) {
	w := ReviewWeights(json.RawMessage(`{"scoring":{"bug":10,"warn":"wrong","info":-3}}`))
	if w != (ReviewScoreWeights{Bug: 10, Warn: 5, Info: -3}) {
		t.Fatal(w)
	}
	if ReviewScore(2, 1, 0, w, false) != 75 || ReviewScore(0, 0, 0, w, true) != 0 {
		t.Fatal("source score")
	}
	goals := int64(89)
	if ReviewBlendedScore(80, &goals) != 84 {
		t.Fatal("integer mean")
	}
	v := ReviewVerdictFor("done", false, false, 100, 80, "main")
	if v.Complete || v.Passed || v.Reason != "review coverage incomplete or summary fallback not allowed" {
		t.Fatal(v)
	}
	v = ReviewVerdictFor("done", true, true, 100, 80, "main")
	if v.Passed || v.Reason != "empty diff vs main — nothing was reviewed" {
		t.Fatal(v)
	}
}
func TestWorkflowReviewGoalsSkipDecoyPreserveDetails(t *testing.T) {
	score, detail := ReviewGoalsFromReply(`quoted {"name":"decoy"} then {"score":110,"goals":null}`, 73)
	if score != 100 || detail != nil {
		t.Fatal(score, detail)
	}
	score, detail = ReviewGoalsFromReply(`{"goals":[{"name":"x"}]}`, 73)
	raw, _ := orderedjson.Marshal(detail)
	if score != 73 || string(raw) != `[{"name":"x"},{"note":"goals eval reply had no overall score"}]` {
		t.Fatal(score, string(raw))
	}
	score, detail = ReviewGoalsFromReply(`{"score":1.5}`, 73)
	raw, _ = orderedjson.Marshal(detail)
	if score != 73 || string(raw) != `[{"note":"goals eval reply not parseable"}]` {
		t.Fatal(score, string(raw))
	}
}
func TestWorkflowReviewAggregateRequiresEveryTarget(t *testing.T) {
	a, _ := orderedjson.Decode([]byte(`{"repo_id":"a","score":92,"passed":true}`))
	b, _ := orderedjson.Decode([]byte(`{"repo_id":"b","score":80,"passed":true}`))
	out, passed := ReviewAggregateOutputs([]*orderedjson.Object{a.(*orderedjson.Object), b.(*orderedjson.Object)}, 3)
	raw, _ := orderedjson.Marshal(out)
	if passed || string(raw) != `{"repo_id":"a","score":80,"passed":false,"repos":[{"repo_id":"a"},{"repo_id":"b"}],"reviews":[{"repo_id":"a","score":92,"passed":true},{"repo_id":"b","score":80,"passed":true}]}` {
		t.Fatal(passed, string(raw))
	}
	original, _ := orderedjson.Marshal(a)
	if string(original) != `{"repo_id":"a","score":92,"passed":true}` {
		t.Fatal("mutated first", string(original))
	}
}
