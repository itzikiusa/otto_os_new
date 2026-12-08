package vaultdocs

import (
	"context"
	"testing"
)

func TestSourceFreshRoundExactConfiguredPair(t *testing.T) {
	configured := []Reviewer{{State: "done", Findings: []Finding{}}, {Index: 1, State: "error", Skill: "vault-api-review", Focus: strptr("request bodies"), Findings: []Finding{}}}
	round := FreshReviewRound(2, configured)
	if round.Iteration != 2 {
		t.Fatal(round)
	}
	if round.State != "reviewing" {
		t.Fatal(round)
	}
	if len(round.Reviewers) != 2 {
		t.Fatal(round)
	}
	for _, r := range round.Reviewers {
		if r.State != "pending" || r.SessionID != nil || len(r.Findings) != 0 || r.Error != nil {
			t.Fatal(r)
		}
	}
	if round.Reviewers[1].Skill != "vault-api-review" {
		t.Fatal(round)
	}
	if round.Reviewers[1].Focus == nil || *round.Reviewers[1].Focus != "request bodies" {
		t.Fatal(round)
	}
	if round.Revision.State != "skipped" {
		t.Fatal(round)
	}
}
func TestSourceRoundOutcomeExactMixedCases(t *testing.T) {
	clean := []Reviewer{{State: "done", Findings: []Finding{}}}
	if ReviewRoundOutcomeFor(clean, 1, 3) != ReviewClean {
		t.Fatal("clean")
	}
	dirty := []Reviewer{{State: "done", Findings: []Finding{{Severity: "major", Category: "api", Summary: "Missing body", Evidence: []FindingEvidence{{RepoPath: strptr("src/api.rs"), Line: func() *uint32 { x := uint32(9); return &x }()}}, MissedItem: "request schema", RequiredFix: "document it"}}}}
	if ReviewRoundOutcomeFor(dirty, 1, 3) != ReviewRevise {
		t.Fatal("revise")
	}
	if ReviewRoundOutcomeFor(dirty, 3, 3) != ReviewExhausted {
		t.Fatal("exhausted")
	}
	partial := []Reviewer{{State: "done", Findings: []Finding{}}, {State: "error", Findings: []Finding{}}}
	if ReviewRoundOutcomeFor(partial, 1, 3) != ReviewError {
		t.Fatal("partial failure cannot be clean")
	}
}
func TestSourceErroredWriterWaitWindowExcludesSelfAndMissingRun(t *testing.T) {
	s := registryFixture(t)
	v := recoveryRun()
	for i := range v.Agents {
		v.Agents[i].Index = uint(i)
	}
	v.Agents[0].State = "error"
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	if !s.writersStageOpen(v.ID, 0) {
		t.Fatal("moving peers ignored")
	}
	if !s.writersStageOpen(v.ID, 1) {
		t.Fatal("pending peer ignored")
	}
	s.withRun(v.ID, func(r *Run) { r.Agents[1].State = "done"; r.Agents[2].State = "error" })
	if s.writersStageOpen(v.ID, 0) {
		t.Fatal("terminal peers kept stage open")
	}
	if s.writersStageOpen(v.ID, 2) {
		t.Fatal("self kept stage open")
	}
	if s.writersStageOpen("nope", 0) {
		t.Fatal("missing run stage open")
	}
}
func TestSourceClosedRetryLeavesErrorAndNoRequestWithLivePeer(t *testing.T) {
	entry := &runEntry{run: recoveryRun()}
	entry.run.State = "reviewing"
	entry.run.Review.CurrentIteration = 1
	entry.run.Review.Rounds = []ReviewRound{{Iteration: 1, State: "reviewing", Reviewers: []Reviewer{{State: "error"}, {State: "running"}}, Revision: DefaultRevision()}}
	entry.retries.Close(reviewerRetryKey(1, 0))
	index := uint(0)
	if _, _, e := activateReviewRetry(entry, 1, &index); e == nil {
		t.Fatal("closed reviewer accepted")
	}
	if entry.run.Review.Rounds[0].Reviewers[0].State != "error" {
		t.Fatal("closed retry mutated slot")
	}
	if !entry.retries.NothingRequested() {
		t.Fatal("closed retry enqueued")
	}
	entry.run.State = "running"
	entry.run.Agents[0].State = "error"
	entry.retries.Close(0)
	if _, _, e := authorRetryTarget(entry, 0); e == nil {
		t.Fatal("closed writer accepted")
	}
	if entry.run.Agents[0].State != "error" {
		t.Fatal("closed writer mutated")
	}
	if !entry.retries.NothingRequested() {
		t.Fatal("closed writer enqueued")
	}
}
func TestSourceRetryCompositionKeepsImmutableConfiguration(t *testing.T) {
	finding := Finding{Summary: "Missing response"}
	completed := Reviewer{State: "done", Findings: []Finding{finding}}
	failed := Reviewer{Index: 1, State: "error", SessionID: strptr("failed-session"), Error: strptr("malformed JSON")}
	entry := &runEntry{run: recoveryRun()}
	entry.run.State = "reviewing"
	entry.run.Review = Review{State: "reviewing", MaxIterations: 3, CurrentIteration: 1, Reviewers: []Reviewer{completed, failed}, Rounds: []ReviewRound{{Iteration: 1, State: "reviewing", Reviewers: cloneReviewers([]Reviewer{completed, failed}), Revision: DefaultRevision()}}}
	index := uint(1)
	sid, key, e := activateReviewRetry(entry, 1, &index)
	if e != nil {
		t.Fatal(e)
	}
	if sid == nil || *sid != "failed-session" {
		t.Fatal(sid)
	}
	if key != reviewerRetryKey(1, 1) {
		t.Fatal(key)
	}
	if !entry.retries.IsRequested(key) {
		t.Fatal("no retry signal")
	}
	if entry.run.Review.Rounds[0].Reviewers[0].State != "done" {
		t.Fatal("peer reset")
	}
	if entry.run.Review.Rounds[0].Reviewers[0].Findings[0].Summary != finding.Summary {
		t.Fatal("peer finding lost")
	}
	if entry.run.Review.Rounds[0].Reviewers[1].State != "pending" || entry.run.Review.Rounds[0].Reviewers[1].Error != nil {
		t.Fatal("requested slot not reset")
	}
	if entry.run.Review.Reviewers[0].State != "done" || len(entry.run.Review.Reviewers[0].Findings) != 1 || entry.run.Review.Reviewers[0].Findings[0].Summary != finding.Summary || entry.run.Review.Reviewers[1].State != "error" || entry.run.Review.Reviewers[1].SessionID == nil || *entry.run.Review.Reviewers[1].SessionID != "failed-session" {
		t.Fatal("immutable top-level reviewer config modified")
	}
	if entry.run.Review.Reviewers[1].Error == nil || *entry.run.Review.Reviewers[1].Error != "malformed JSON" {
		t.Fatal("configured failed reviewer error changed")
	}
	entry.run.Review.Rounds[0].Revision = Revision{State: "error", Error: strptr("revision failed"), ChangedPaths: []string{"old.md"}}
	resetRevisionForRetry(&entry.run, 1)
	if entry.run.Review.Rounds[0].Revision.State != "pending" || entry.run.Review.Rounds[0].Revision.Error != nil || len(entry.run.Review.Rounds[0].Revision.ChangedPaths) != 0 {
		t.Fatal("revision retry did not reset only its output")
	}
	if len(entry.run.Review.Reviewers[0].Findings) != 1 {
		t.Fatal("revision retry erased configured peer findings")
	}
	if _, _, e = activateReviewRetry(entry, 2, &index); e == nil {
		t.Fatal("inactive round retry accepted")
	}
}
