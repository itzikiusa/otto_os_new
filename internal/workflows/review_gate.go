package workflows

import (
	"encoding/json"
	"fmt"
	"otto/internal/orderedjson"
	"otto/internal/textutil"
	"strconv"
)

// ReviewScoreWeights are source deductions over open findings only.
type ReviewScoreWeights struct {
	Bug  int64 `json:"bug"`
	Warn int64 `json:"warn"`
	Info int64 `json:"info"`
}

func reviewI64(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, e := strconv.ParseInt(string(n), 10, 64)
	return i, e == nil
}
func reviewObjectGet(v any, key string) any {
	if o, ok := v.(*orderedjson.Object); ok {
		x, _ := o.Get(key)
		return x
	}
	return nil
}
func ReviewWeights(params json.RawMessage) ReviewScoreWeights {
	w := ReviewScoreWeights{20, 5, 5}
	v, e := orderedjson.Decode(params)
	if e != nil {
		return w
	}
	s := reviewObjectGet(v, "scoring")
	if n, ok := reviewI64(reviewObjectGet(s, "bug")); ok {
		w.Bug = n
	}
	if n, ok := reviewI64(reviewObjectGet(s, "warn")); ok {
		w.Warn = n
	}
	if n, ok := reviewI64(reviewObjectGet(s, "info")); ok {
		w.Info = n
	}
	return w
}
func ReviewScore(bugs, warns, infos uint64, w ReviewScoreWeights, noChanges bool) int64 {
	if noChanges {
		return 0
	}
	return reviewClamp(100 - int64(bugs)*w.Bug - int64(warns)*w.Warn - int64(infos)*w.Info)
}
func reviewClamp(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
func ReviewBlendedScore(review int64, goals *int64) int64 {
	if goals == nil {
		return review
	}
	return (review + *goals) / 2
}

type ReviewVerdict struct {
	Complete bool   `json:"complete"`
	Passed   bool   `json:"passed"`
	Reason   string `json:"reason"`
}

func ReviewVerdictFor(status string, coverage, noChanges bool, score, threshold int64, base string) ReviewVerdict {
	v := ReviewVerdict{Complete: status == "done" && coverage}
	v.Passed = v.Complete && !noChanges && score >= threshold
	switch {
	case v.Passed:
		v.Reason = "passed"
	case !v.Complete:
		if status == "done" {
			v.Reason = "review coverage incomplete or summary fallback not allowed"
		} else {
			v.Reason = fmt.Sprintf("review did not complete (status: %s)", status)
		}
	case noChanges:
		v.Reason = "empty diff vs " + base + " — nothing was reviewed"
	default:
		v.Reason = fmt.Sprintf("below threshold (%d < %d)", score, threshold)
	}
	return v
}
func reviewNote(s string) *orderedjson.Object { o := orderedjson.New(); o.Set("note", s); return o }

// ReviewGoalsFromReply reuses the shared source fence/balanced-object scanner.
func ReviewGoalsFromReply(reply string, reviewScore int64) (int64, any) {
	var found any
	_, ok := textutil.ExtractJSONRawWhere(reply, func(raw string) bool {
		v, e := orderedjson.Decode([]byte(raw))
		if e != nil {
			return false
		}
		_, scoreOK := reviewI64(reviewObjectGet(v, "score"))
		_, goalsOK := reviewObjectGet(v, "goals").([]any)
		if scoreOK || goalsOK {
			found = v
			return true
		}
		return false
	})
	if !ok {
		return reviewScore, []any{reviewNote("goals eval reply not parseable")}
	}
	if gs, ok := reviewI64(reviewObjectGet(found, "score")); ok {
		detail, exists := found.(*orderedjson.Object).Get("goals")
		if !exists {
			detail = []any{}
		}
		return reviewClamp(gs), detail
	}
	detail, _ := reviewObjectGet(found, "goals").([]any)
	detail = append(detail, reviewNote("goals eval reply had no overall score"))
	return reviewScore, detail
}
func reviewClone(o *orderedjson.Object) *orderedjson.Object {
	out := orderedjson.New()
	o.Range(func(k string, v any) bool {
		raw, _ := orderedjson.Marshal(v)
		copy, _ := orderedjson.Decode(raw)
		out.Set(k, copy)
		return true
	})
	return out
}
func ReviewAggregateOutputs(outs []*orderedjson.Object, nTargets int) (*orderedjson.Object, bool) {
	out := orderedjson.New()
	if len(outs) > 0 {
		out = reviewClone(outs[0])
	}
	passed, _ := reviewObjectGet(out, "passed").(bool)
	if nTargets <= 1 {
		return out, passed
	}
	var score int64
	hasScore := false
	passed = len(outs) == nTargets
	repos := []any{}
	reviews := []any{}
	for _, entry := range outs {
		if n, ok := reviewI64(reviewObjectGet(entry, "score")); ok && (!hasScore || n < score) {
			score = n
			hasScore = true
		}
		p, _ := reviewObjectGet(entry, "passed").(bool)
		passed = passed && p
		repo := orderedjson.New()
		for _, k := range []string{"repo_id", "worktree", "base"} {
			if v, ok := entry.Get(k); ok {
				raw, _ := orderedjson.Marshal(v)
				copy, _ := orderedjson.Decode(raw)
				repo.Set(k, copy)
			}
		}
		repos = append(repos, repo)
		reviews = append(reviews, reviewClone(entry))
	}
	out.Set("score", json.Number(strconv.FormatInt(score, 10)))
	out.Set("passed", passed)
	out.Set("repos", repos)
	out.Set("reviews", reviews)
	return out, passed
}
