//go:build !otto_git_plugin_only

package skillevalscore

import (
	"context"
	"encoding/json"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Service, skillmodel.SkillEval, skillmodel.EvalIteration) {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "score.sqlite"))
	must(t, e)
	t.Cleanup(func() { db.Close() })
	u, e := identity.New(db).Create(ctx, "scorer", "unused", "Private", true)
	must(t, e)
	ws, e := workspaces.New(db).Create(ctx, "fixture", t.TempDir(), u.ID)
	must(t, e)
	bus, e := events.NewBus(128)
	must(t, e)
	p, e := proof.New(proof.Options{Store: db, Events: bus})
	must(t, e)
	repo := skillrepo.NewEvals(db)
	s, e := New(Options{Store: db, Evals: repo, Proof: p, Git: gitservice.NewStore(db), Events: bus})
	must(t, e)
	ev, e := repo.CreateEval(ctx, ws.ID, "skill", "task", "fixture", 1, orderedjson.New())
	must(t, e)
	it, e := repo.AddIteration(ctx, ev.ID, 1, nil, "skill", "body", "fixture", []skillmodel.EvalValidationState{})
	must(t, e)
	return s, ev, it
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func ptr[T any](v T) *T { return &v }
func packFor(t *testing.T, s *Service, ev skillmodel.SkillEval, it *skillmodel.EvalIteration) proof.Pack {
	p, e := s.options.Proof.Gate(context.Background(), proof.WorkItemTask, it.ID, ev.WorkspaceID, "fixture", "otto")
	must(t, e)
	it.ProofPackID = &p.ID
	return p
}
func TestSourceValidationRetryKeepsLatestPersistedHumanRating(t *testing.T) {
	s, ev, it := fixture(t)
	ctx := context.Background()
	p := packFor(t, s, ev, &it)
	previous := defaultScore()
	previous.Human = skillmodel.HumanScore{Rating: ptr(uint8(5)), Score: 100, Note: "before retry", Rater: "editor"}
	must(t, s.options.Evals.SetIterScoring(ctx, it.ID, previous, &p.ID))
	must(t, s.options.Evals.SetIterHuman(ctx, it.ID, 1, "latest rating", "editor"))
	fresh, e := s.options.Evals.GetIteration(ctx, it.ID)
	must(t, e)
	score, id, e := s.RescoreValidation(ctx, ev, fresh, &previous)
	must(t, e)
	must(t, s.options.Evals.SetIterScoring(ctx, it.ID, score, &id))
	stored, e := s.options.Evals.GetIteration(ctx, it.ID)
	must(t, e)
	if stored.HumanRating == nil || *stored.HumanRating != 1 || stored.Scoring.Human.Rating == nil || *stored.Scoring.Human.Rating != 1 || stored.Scoring.Human.Note != "latest rating" || stored.Scoring.Composite != 20 {
		t.Fatal(stored)
	}
	arts, e := s.options.Proof.Repository().ListArtifacts(ctx, p.ID)
	must(t, e)
	found := false
	for _, a := range arts {
		if a.Kind == proof.ArtifactApproval {
			found = true
		}
	}
	if !found {
		t.Fatal("retry must repair approval")
	}
}
func TestSourceErroredFailedRetryReplacesPassedReviewEvidence(t *testing.T) {
	s, ev, it := fixture(t)
	ctx := context.Background()
	p := packFor(t, s, ev, &it)
	agent := func(status string, f []skillmodel.EvalFinding) skillmodel.EvalValidationState {
		return skillmodel.EvalValidationState{Validation: "fixture", Name: "fixture", Provider: "fixture", Status: status, Findings: f, Score: 100, Passed: len(f) == 0}
	}
	it.Agents = []skillmodel.EvalValidationState{agent("done", []skillmodel.EvalFinding{})}
	sig, e := s.reviewSignal(ctx, p, it)
	must(t, e)
	if sig.Score != 100 {
		t.Fatal(sig)
	}
	for _, a := range []skillmodel.EvalValidationState{agent("error", []skillmodel.EvalFinding{}), agent("done", []skillmodel.EvalFinding{{Severity: "fail", Issue: "regression"}})} {
		it.Agents = []skillmodel.EvalValidationState{a}
		old := defaultScore()
		old.Composite = 100
		old.ProofStatus = "passed"
		score, _, e := s.RescoreValidation(ctx, ev, it, &old)
		must(t, e)
		if score.Review.Score >= 100 || score.ProofStatus == "passed" {
			t.Fatal(score)
		}
		arts, e := s.options.Proof.Repository().ListArtifacts(ctx, p.ID)
		must(t, e)
		found := false
		for _, a := range arts {
			if a.Kind == proof.ArtifactReview && a.Status == proof.ArtifactFailed {
				found = true
			}
		}
		if !found {
			t.Fatal("stale passing review")
		}
	}
}
func TestMissingWorktreeAndPreCanceledScoreNeverLaunchCommands(t *testing.T) {
	s, ev, it := fixture(t)
	ctx := context.Background()
	var cancel atomic.Bool
	weights := skillmodel.ScoreWeights{Lint: 1}
	score, id, e := s.ScoreIteration(ctx, ev, it, nil, weights, nil, ptr("must-never-execute"), ptr("must-never-execute"), &cancel)
	must(t, e)
	if id != "" || score.Weights != weights || score.Composite != 0 {
		t.Fatal(score, id)
	}
	it.WorktreePath = ptr(t.TempDir())
	cancel.Store(true)
	_, _, e = s.ScoreIteration(ctx, ev, it, nil, weights, nil, ptr("must-never-execute"), ptr("must-never-execute"), &cancel)
	if e == nil || e.Error() != (core.Error{Kind: core.Conflict, Detail: "evaluation cancelled"}).Error() {
		t.Fatal(e)
	}
	packs, e := s.options.Proof.Repository().FindByWorkItem(ctx, proof.WorkItemTask, it.ID)
	must(t, e)
	if packs != nil {
		t.Fatal("canceled scorer created pack")
	}
}
func TestPublishRetryUsesFreshAgentsDenominatorAndPublication(t *testing.T) {
	s, ev, it := fixture(t)
	ctx := context.Background()
	p := packFor(t, s, ev, &it)
	prior := defaultScore()
	must(t, s.options.Evals.SetIterScoring(ctx, it.ID, prior, &p.ID))
	must(t, s.options.Evals.SetIterAgents(ctx, it.ID, []skillmodel.EvalValidationState{{Validation: "a", Name: "a", Provider: "fixture", Status: "done", Score: 80, Findings: []skillmodel.EvalFinding{}}, {Validation: "b", Name: "b", Provider: "fixture", Status: "error", Score: 100, Findings: []skillmodel.EvalFinding{}}}))
	must(t, s.PublishValidationRetry(ctx, ev.ID, it.ID, &prior))
	fresh, e := s.options.Evals.GetIteration(ctx, it.ID)
	must(t, e)
	if fresh.Score != 40 || fresh.Status != "done" || fresh.Note != "validation retry complete" || fresh.Scoring == nil || fresh.Scoring.Review.Score != 0 {
		t.Fatal(fresh)
	}
}
func TestRescoreHumanPreservesIntentionalZeroWeightsAndPackOwnership(t *testing.T) {
	s, ev, it := fixture(t)
	ctx := context.Background()
	z := skillmodel.EvalScore{}
	it.Scoring = &z
	score, id, e := s.RescoreWithHuman(ctx, ev, it, 5, "note", "")
	must(t, e)
	if score.Weights != (skillmodel.ScoreWeights{}) || score.Composite != 0 || id == "" {
		t.Fatal(score, id)
	}
	it.ProofPackID = nil
	_, _, e = s.RescoreValidation(ctx, ev, it, nil)
	if e == nil || !strings.Contains(e.Error(), "iteration has no proof pack") {
		t.Fatal(e)
	}
	other := it
	other.ID = "foreign"
	p := packFor(t, s, ev, &other)
	it.ProofPackID = &p.ID
	_, _, e = s.RescoreValidation(ctx, ev, it, nil)
	if e == nil || !strings.Contains(e.Error(), "belongs to another iteration") {
		t.Fatal(e)
	}
}
func TestUpdateGuardIsSharedCancellableAndDoesNotRetainHistory(t *testing.T) {
	ctx := context.Background()
	release, e := UpdateGuard(ctx, "same")
	must(t, e)
	other, e := UpdateGuard(ctx, "other")
	must(t, e)
	other()
	c, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, e = UpdateGuard(c, "same")
	if e == nil {
		t.Fatal("waiter skipped lock")
	}
	release()
	release()
	again, e := UpdateGuard(ctx, "same")
	must(t, e)
	again()
	if updateLocks.Len() != 0 {
		t.Fatal("completed IDs retained")
	}
}
func TestConstructorSelectedAuthorityAndHelpers(t *testing.T) {
	s, _, _ := fixture(t)
	o := s.options
	for _, change := range []func(*Options){func(o *Options) { o.Store = nil }, func(o *Options) { o.Evals = nil }, func(o *Options) { o.Proof = nil }, func(o *Options) { o.Git = nil }, func(o *Options) { o.Events = nil }, func(o *Options) { o.Evals = skillrepo.NewEvals(nil) }} {
		bad := o
		change(&bad)
		if _, e := New(bad); e == nil {
			t.Fatal("accepted incomplete host")
		}
	}
	if !s.UsesStore(o.Store) || s.UsesStore(nil) || !s.UsesEvents(o.Events) || s.UsesEvents(nil) {
		t.Fatal("authority identity")
	}
	if packTitle(skillmodel.SkillEval{SourceSkill: "s", Task: strings.Repeat("界", 61)}) != "eval: s · "+strings.Repeat("界", 60) {
		t.Fatal("rune title")
	}
	for raw, want := range map[string]uint32{`18446744073709551615`: 4294967295, `4294967296`: 0, `1.0`: 0, `-1`: 0} {
		if got := metaU32(proof.Artifact{Metadata: map[string]any{"n": json.Number(raw)}}, "n"); got != want {
			t.Fatal(raw, got, want)
		}
	}
}

func TestAtomicCancellationInterruptsActualBlockedWriterBeforeGit(t *testing.T) {
	s, ev, it := fixture(t)
	ctx := context.Background()
	it.WorktreePath = ptr(t.TempDir())
	// This private pool normally admits two writers: hold its sole connection
	// before scoring so no Git or command stage is reachable by this worker.
	s.options.Store.Writer.SetMaxOpenConns(1)
	conn, e := s.options.Store.Writer.Conn(ctx)
	must(t, e)
	defer conn.Close()
	stats := s.options.Store.Writer.Stats()
	if stats.MaxOpenConnections != 1 || stats.InUse != 1 || stats.Idle != 0 {
		t.Fatal("private writer is not exclusively held before scoring", stats)
	}
	before := stats.WaitCount
	var cancel atomic.Bool
	done := make(chan error, 1)
	go func() {
		_, _, e := s.ScoreIteration(ctx, ev, it, nil, skillmodel.DefaultScoreWeights(), nil, ptr("never-execute"), ptr("never-execute"), &cancel)
		done <- e
	}()
	defer func() {
		cancel.Store(true)
		conn.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("owned scorer did not settle")
		}
	}()
	deadline := time.After(time.Second)
	for s.options.Store.Writer.Stats().WaitCount == before {
		select {
		case <-deadline:
			t.Fatal("scorer never reached actual writer wait")
		case <-time.After(time.Millisecond):
		}
	}
	cancel.Store(true)
	select {
	case e = <-done:
		done <- e
		if e == nil || e.Error() != (core.Error{Kind: core.Conflict, Detail: "evaluation cancelled"}).Error() {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("AtomicBool did not cancel actual SQLite wait")
	}
	conn.Close()
	p, e := s.options.Proof.Repository().FindByWorkItem(ctx, proof.WorkItemTask, it.ID)
	must(t, e)
	if p != nil {
		t.Fatal("late canceled proof mutation")
	}
}
