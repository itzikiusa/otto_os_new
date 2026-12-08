package skillrepo

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"otto/internal/orderedjson"
	sm "otto/internal/skillmodel"
)

func TestEvalMaterializedConfigAndRowFallbacks(t *testing.T) {
	ctx := context.Background()
	store := evalPrivateStore(t)
	r := NewEvals(store)
	if !r.UsesStore(store) || NewEvals(nil).UsesStore(store) || r.UsesStore(nil) {
		t.Fatal("borrowed store identity")
	}
	config, e := orderedjson.Decode([]byte(`{"z":8.016964310355091e-172,"a":1.0,"zero":-0.0,"u64":18446744073709551615}`))
	evalMust(t, e)
	want, e := orderedjson.Marshal(config)
	evalMust(t, e)
	v, e := r.CreateEval(ctx, "ws", "skill", "task", "cli", math.MaxUint32, config)
	evalMust(t, e)
	var raw string
	evalMust(t, store.Reader.QueryRow(`SELECT config_json FROM skill_evals WHERE id=?`, v.ID).Scan(&raw))
	if raw != string(want) {
		t.Fatalf("materialized config rewritten: %s != %s", raw, want)
	}
	// A database read is a fresh source Value parse; writes must not reparse the
	// already materialized caller value before persistence.
	if v.TargetIterations != math.MaxUint32 {
		t.Fatal("u32 boundary")
	}
	it := evalIteration(t, r, v.ID, nil)
	_, e = store.Writer.Exec(`UPDATE skill_evals SET config_json=x'ff',mode=x'ff',composite_score='bad' WHERE id=?`, v.ID)
	evalMust(t, e)
	_, e = store.Writer.Exec(`UPDATE skill_eval_iterations SET agents_json='[null]',scoring_json='{}',human_rating=-8,human_note=NULL,human_rater=NULL,proof_pack_id=x'ff' WHERE id=?`, it.ID)
	evalMust(t, e)
	got, e := r.GetEval(ctx, v.ID)
	evalMust(t, e)
	if got.Config != nil || got.Mode != "generate" || got.CompositeScore != nil {
		t.Fatalf("source try_get/default fields: %+v", got)
	}
	ii := got.Iterations[0]
	if len(ii.Agents) != 0 || ii.Scoring != nil || ii.ProofPackID != nil || ii.HumanNote != "" || ii.HumanRater != "" || ii.HumanRating == nil || *ii.HumanRating != 0 {
		t.Fatalf("iteration defaults: %+v", ii)
	}
	_, e = store.Writer.Exec(`UPDATE skill_eval_iterations SET human_rating=999 WHERE id=?`, it.ID)
	evalMust(t, e)
	ii, e = r.GetIteration(ctx, it.ID)
	evalMust(t, e)
	if ii.HumanRating == nil || *ii.HumanRating != 5 {
		t.Fatal("stored rating clamp")
	}
	_, e = store.Writer.Exec(`UPDATE skill_evals SET status='unknown' WHERE id=?`, v.ID)
	evalMust(t, e)
	_, e = r.GetEval(ctx, v.ID)
	if e == nil || !strings.Contains(e.Error(), "bad skill eval status") {
		t.Fatalf("unknown enum: %v", e)
	}
}

func TestEvalOptionalMutationsAndAdmissionBoundaries(t *testing.T) {
	ctx := context.Background()
	r := NewEvals(evalPrivateStore(t))
	v := evalCreate(t, r, "ws", "skill", "task", "cli", 1)
	it := evalIteration(t, r, v.ID, []sm.EvalValidationState{evalAgent("a", "pending")})
	evalMust(t, r.SetIterImpl(ctx, it.ID, nil, "summary", nil))
	evalMust(t, r.SetIterImprovement(ctx, it.ID, nil, "improved", "diff"))
	evalMust(t, r.SetIterAgentAt(ctx, it.ID, math.MaxUint64, evalAgent("new", "done")))
	ii, e := r.GetIteration(ctx, it.ID)
	evalMust(t, e)
	if len(ii.Agents) != 1 || ii.Agents[0].Status != "pending" || ii.ImplSessionID != nil || ii.WorktreePath != nil || ii.SkillAfter != nil || ii.ImplSummary != "summary" {
		t.Fatalf("nullable/out-of-range mutation: %+v", ii)
	}
	ok, e := r.BeginValidationRetry(ctx, v.ID, it.ID, 0, evalAgent("a", "pending"))
	evalMust(t, e)
	if ok {
		t.Fatal("running cannot retry")
	}
	evalMust(t, r.SetStatus(ctx, v.ID, sm.EvalDone, nil))
	ok, e = r.BeginValidationRetry(ctx, v.ID, it.ID, 1, evalAgent("a", "pending"))
	evalMust(t, e)
	if ok {
		t.Fatal("absent array index cannot retry")
	}
	ok, e = r.BeginValidationRetry(ctx, v.ID, it.ID, 0, evalAgent("a", "pending"))
	evalMust(t, e)
	if !ok {
		t.Fatal("valid retry")
	}
	ii, e = r.GetIteration(ctx, it.ID)
	evalMust(t, e)
	if ii.Scoring != nil {
		t.Fatal("source json_set(NULL) must stay NULL")
	}
	evalMust(t, r.SetScoredSummary(ctx, v.ID, "headline", 9, 42.5, nil))
	got, e := r.GetEval(ctx, v.ID)
	evalMust(t, e)
	if got.BestIteration == nil || *got.BestIteration != 9 || got.BestScore == nil || *got.BestScore != 42.5 || got.CompositeScore != nil {
		t.Fatal("scored summary required/optional boundaries")
	}
	if e = r.SetPromoted(ctx, "missing", "actor"); e == nil || !strings.Contains(e.Error(), "skill evaluation missing") {
		t.Fatalf("missing promotion: %v", e)
	}
}

func TestEvalPublishedSelectionRollbackAndRawCursor(t *testing.T) {
	ctx := context.Background()
	store := evalPrivateStore(t)
	r := NewEvals(store)
	v := evalCreate(t, r, "ws", "skill", "task", "cli", 2)
	a := evalIteration(t, r, v.ID, nil)
	b, e := r.AddIteration(ctx, v.ID, 2, nil, "s", "body", "cli", nil)
	evalMust(t, e)
	score := evalScoreDefault()
	score.Composite = 90
	score.ProofStatus = "passed"
	evalMust(t, r.PublishIterScoring(ctx, v.ID, a.ID, score, "pack", nil, "first"))
	evalMust(t, r.PublishIterScoring(ctx, v.ID, b.ID, score, "pack", nil, "tie"))
	got, e := r.GetEval(ctx, v.ID)
	evalMust(t, e)
	if got.BestIteration == nil || *got.BestIteration != 2 || got.Summary != "tie · best score 90" {
		t.Fatalf("source max score then latest iter: %+v", got)
	}
	pending := score
	pending.ProofStatus = "pending"
	evalMust(t, r.BeginHumanRating(ctx, v.ID, b.ID, pending))
	evalMust(t, r.PublishIterScoring(ctx, v.ID, a.ID, score, "pack", nil, "remaining"))
	got, e = r.GetEval(ctx, v.ID)
	evalMust(t, e)
	if *got.BestIteration != 1 {
		t.Fatal("pending excluded from published selection")
	}
	before, e := json.Marshal(got)
	evalMust(t, e)
	e = r.BeginHumanRating(ctx, "wrong-eval", a.ID, pending)
	if e == nil {
		t.Fatal("foreign iteration accepted")
	}
	after, e := r.GetEval(ctx, v.ID)
	evalMust(t, e)
	afterRaw, e := json.Marshal(after)
	evalMust(t, e)
	if string(before) != string(afterRaw) {
		t.Fatal("failed admission mutated run")
	}
	// Cursor must preserve the stored offset spelling, not reconstructed UTC.
	other := evalCreate(t, r, "ws", "skill", "other", "cli", 1)
	rawDate := "2026-01-01T01:00:00+01:00"
	_, e = store.Writer.Exec(`UPDATE skill_evals SET created_at=? WHERE id IN (?,?)`, rawDate, v.ID, other.ID)
	evalMust(t, e)
	page, e := r.ListSummaries(ctx, "ws", nil, 1, nil)
	evalMust(t, e)
	if page.NextCursor == nil || !strings.HasPrefix(*page.NextCursor, rawDate+"|") {
		t.Fatalf("raw cursor: %+v", page.NextCursor)
	}
}

func TestEvalDeleteUsesSourceSeparateWritesAndCancelledWriter(t *testing.T) {
	ctx := context.Background()
	store := evalPrivateStore(t)
	r := NewEvals(store)
	v := evalCreate(t, r, "ws", "skill", "task", "cli", 1)
	it := evalIteration(t, r, v.ID, nil)
	_, e := store.Writer.Exec(`CREATE TRIGGER reject_eval_delete BEFORE DELETE ON skill_evals BEGIN SELECT RAISE(ABORT,'retain parent');END`)
	evalMust(t, e)
	if e = r.Delete(ctx, v.ID); e == nil {
		t.Fatal("parent deletion trigger")
	}
	var n int
	evalMust(t, store.Reader.QueryRow(`SELECT count(*) FROM skill_eval_iterations WHERE id=?`, it.ID).Scan(&n))
	if n != 0 {
		t.Fatal("source first independent write must remain committed")
	}
	if _, e = r.GetEval(ctx, v.ID); e != nil {
		t.Fatal("parent retained", e)
	}
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- store.WithWrite(ctx, func(*sql.Tx) error { close(held); <-release; return nil }) }()
	<-held
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	e = r.SetSummary(cancelled, v.ID, "late", nil, nil)
	close(release)
	evalMust(t, <-done)
	if e == nil {
		t.Fatal("cancelled write admitted")
	}
	got, e := r.GetEval(ctx, v.ID)
	evalMust(t, e)
	if got.Summary == "late" {
		t.Fatal("late mutation")
	}
}
