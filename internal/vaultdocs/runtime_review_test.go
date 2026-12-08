package vaultdocs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/core"
	"sync"
	"sync/atomic"
	"testing"
)

const runtimeFindingJSON = `[{"severity":"major","category":"api","summary":"Missing response body","evidence":[{"repo_path":"src/api.rs","line":7}],"missed_item":"response body","required_fix":"document response"}]`

type scriptedReviewRunner struct {
	mu      sync.Mutex
	outputs map[reviewTurnKind][]string
	seen    []reviewTurnRequest
	scans   atomic.Int32
}

func (r *scriptedReviewRunner) runTurn(ctx context.Context, req reviewTurnRequest, onReady func(string)) (agentrun.TurnResult, error) {
	r.mu.Lock()
	r.seen = append(r.seen, req)
	out := r.outputs[req.kind]
	if len(out) == 0 {
		r.mu.Unlock()
		return agentrun.TurnResult{}, fmt.Errorf("no scripted output for %+v", req.kind)
	}
	r.outputs[req.kind] = out[1:]
	r.mu.Unlock()
	sid := fmt.Sprintf("test-%s-%d-%d", req.kind.role, req.kind.iteration, req.kind.index)
	onReady(sid)
	if e := os.WriteFile(req.resultPath, []byte(out[0]), 0600); e != nil {
		return agentrun.TurnResult{}, e
	}
	return agentrun.TurnResult{SessionID: sid, Reply: "scripted"}, nil
}
func (r *scriptedReviewRunner) scan(context.Context, int64) { r.scans.Add(1) }
func (r *scriptedReviewRunner) attempts(kind reviewTurnKind) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, req := range r.seen {
		if req.kind == kind {
			n++
		}
	}
	return n
}
func reviewerKind(iteration uint8, index uint) reviewTurnKind {
	return reviewTurnKind{role: "reviewer", iteration: iteration, index: index}
}
func revisionKind(iteration uint8) reviewTurnKind {
	return reviewTurnKind{role: "revision", iteration: iteration}
}
func runtimeReviewFixture(t *testing.T, max uint8, count int) (*Service, string, *contextengine.StagedSkillPackages) {
	t.Helper()
	s := registryFixture(t)
	s.tempDir = t.TempDir()
	run := recoveryRun()
	run.ID = "test-review-" + core.NewID()
	run.State = "running"
	run.Review = Review{State: "pending", MaxIterations: max, Reviewers: []Reviewer{}, Rounds: []ReviewRound{}}
	for i := 0; i < count; i++ {
		run.Review.Reviewers = append(run.Review.Reviewers, Reviewer{Index: uint(i), Provider: "fixture", Skill: "vault-docs-review", State: "pending", Findings: []Finding{}})
	}
	if e := s.insertRun(context.Background(), run); e != nil {
		t.Fatal(e)
	}
	packages := &contextengine.StagedSkillPackages{Root: t.TempDir(), Files: map[string][]string{"vault-docs-review": {"SKILL.md"}}}
	return s, run.ID, packages
}
func TestSourceReviewLoopDirtyRevisionThenAllClean(t *testing.T) {
	s, id, packages := runtimeReviewFixture(t, 3, 2)
	runner := &scriptedReviewRunner{outputs: map[reviewTurnKind][]string{reviewerKind(1, 0): {"[]"}, reviewerKind(1, 1): {runtimeFindingJSON}, revisionKind(1): {`{"written":["docs/api.md","coverage.md"]}`}, reviewerKind(2, 0): {"[]"}, reviewerKind(2, 1): {"[]"}}}
	got := s.runReviewLoopWithRunner(runner, id, 1, "/private/fixture", "document everything", "docs", writerSpec{provider: "fixture"}, "author-1", packages)
	if got.kind != reviewLoopClean {
		t.Fatal(got)
	}
	run, _ := s.snapshot(id)
	if run.Review.State != "clean" || run.Review.CurrentIteration != 2 || len(run.Review.Rounds) != 2 || run.Review.Rounds[0].State != "revised" || run.Review.Rounds[0].Revision.State != "done" || len(run.Review.Rounds[0].Revision.ChangedPaths) != 2 || run.Review.Rounds[0].Revision.ChangedPaths[0] != "docs/api.md" || run.Review.Rounds[0].Revision.ChangedPaths[1] != "coverage.md" || run.Review.Rounds[1].State != "clean" || runner.scans.Load() != 1 {
		t.Fatal(run, runner.scans.Load())
	}
	for _, r := range run.Review.Rounds[1].Reviewers {
		if len(r.Findings) != 0 {
			t.Fatal(r)
		}
	}
	// Each independent round uses fresh sessions; revisions resume the final author.
	for _, req := range runner.seen {
		if req.kind.role == "reviewer" && req.existing != nil {
			t.Fatal("reviewer resumed old session")
		}
		if req.kind.role == "revision" && (req.existing == nil || *req.existing != "author-1") {
			t.Fatal("revision did not resume final author")
		}
	}
}
func TestSourceReviewLoopExhaustsAtExactIterationLimit(t *testing.T) {
	s, id, packages := runtimeReviewFixture(t, 2, 1)
	runner := &scriptedReviewRunner{outputs: map[reviewTurnKind][]string{reviewerKind(1, 0): {runtimeFindingJSON}, revisionKind(1): {`{"written":["docs/api.md"]}`}, reviewerKind(2, 0): {runtimeFindingJSON}}}
	got := s.runReviewLoopWithRunner(runner, id, 1, "/private/fixture", "document everything", "docs", writerSpec{provider: "fixture"}, "author-1", packages)
	run, _ := s.snapshot(id)
	if got.kind != reviewLoopExhausted || run.Review.State != "exhausted" || len(run.Review.Rounds) != 2 || run.Review.Rounds[1].State != "exhausted" || run.Review.Rounds[1].Revision.State != "skipped" {
		t.Fatal(got, run)
	}
}
func TestSourceMalformedReviewerConsumesOnlyTargetedRetry(t *testing.T) {
	s, id, packages := runtimeReviewFixture(t, 1, 1)
	kind := reviewerKind(1, 0)
	runner := &scriptedReviewRunner{outputs: map[reviewTurnKind][]string{kind: {"not-json", "[]"}}}
	_, queue := s.runControl(id)
	if e := queue.Request(reviewerRetryKey(1, 0)); e != nil {
		t.Fatal(e)
	}
	got := s.runReviewLoopWithRunner(runner, id, 1, "/private/fixture", "document everything", "docs", writerSpec{provider: "fixture"}, "author-1", packages)
	run, _ := s.snapshot(id)
	if got.kind != reviewLoopClean || runner.attempts(kind) != 2 || run.Review.Rounds[0].Reviewers[0].State != "done" || len(run.Review.Rounds[0].Reviewers[0].Findings) != 0 {
		t.Fatal(got, run, runner.attempts(kind))
	}
}
func TestRuntimeReviewRefusesMissingPackagesAndHonorsPriorCancel(t *testing.T) {
	s, id, packages := runtimeReviewFixture(t, 1, 1)
	runner := &scriptedReviewRunner{outputs: map[reviewTurnKind][]string{reviewerKind(1, 0): {"not-json"}}}
	got := s.runReviewLoopWithRunner(runner, id, 1, "/private/fixture", "p", "", writerSpec{}, "author", nil)
	if got.kind != reviewLoopError || got.detail != "review skill packages could not be staged" {
		t.Fatal(got)
	}
	cancel, queue := s.runControl(id)
	queue.Close(reviewerRetryKey(1, 0))
	cancel.Store(true)
	got = s.runReviewLoopWithRunner(runner, id, 1, "/private/fixture", "p", "", writerSpec{}, "author", packages)
	if got.kind != reviewLoopCancelled {
		t.Fatal(got)
	}
}
func TestRuntimeResultsRequireExistingIndexedNotesAndPreserveReportedOrder(t *testing.T) {
	p := t.TempDir() + "/results.json"
	os.WriteFile(p, []byte(`{"written":["b.md","missing.md","a.md","b.md"]}`), 0600)
	after := map[string]struct{}{"a.md": {}, "b.md": {}, "new.md": {}}
	got := resolveWritten(p, map[string]struct{}{}, after, "")
	if len(got) != 2 || got[0] != "b.md" || got[1] != "a.md" {
		t.Fatal(got)
	}
	os.WriteFile(p, []byte("malformed"), 0600)
	got = resolveWritten(p, map[string]struct{}{"a.md": {}, "b.md": {}}, after, "")
	if len(got) != 1 || got[0] != "new.md" {
		t.Fatal(got)
	}
	if !runtimeSpawnDeath(errors.New("CLI exited")) || !runtimeSpawnDeath(errors.New("session vanished")) || runtimeSpawnDeath(errors.New("provider failed")) {
		t.Fatal("source transient classifier")
	}
}
