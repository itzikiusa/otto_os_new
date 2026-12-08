package vaultdocs

import (
	"errors"
	"otto/internal/agentrun"
	"testing"
)

func runtimeRun() Run {
	return Run{State: "reviewing", Agents: []Agent{{State: "running"}, {State: "error", Error: runtimeString("old")}}, Summarizer: Summarizer{State: "running"}, Review: Review{Rounds: []ReviewRound{{Iteration: 1, State: "reviewing", Reviewers: []Reviewer{{Index: 0, State: "done", Findings: []Finding{{Summary: "keep"}}}, {Index: 1, State: "error", SessionID: runtimeString("old"), Error: runtimeString("old"), Findings: []Finding{{Summary: "stale"}}}}, Revision: Revision{State: "error", SessionID: runtimeString("author"), ChangedPaths: []string{"old"}, Error: runtimeString("old")}}}}}
}
func runtimeString(s string) *string { return &s }
func TestSourceTargetedRetryResetsPreservePeersAndRevisionSession(t *testing.T) {
	v := runtimeRun()
	resetReviewerForRetry(&v, 1, 1)
	r := v.Review.Rounds[0]
	if r.Reviewers[0].State != "done" || len(r.Reviewers[0].Findings) != 1 || r.Reviewers[1].State != "pending" || r.Reviewers[1].SessionID != nil || r.Reviewers[1].Error != nil || len(r.Reviewers[1].Findings) != 0 {
		t.Fatal(v)
	}
	resetRevisionForRetry(&v, 1)
	a := v.Review.Rounds[0].Revision
	if a.State != "pending" || a.SessionID == nil || *a.SessionID != "author" || a.Error != nil || len(a.ChangedPaths) != 0 {
		t.Fatal(a)
	}
	resetReviewerForRetry(&v, 2, 1)
	resetRevisionForRetry(&v, 2)
	if v.Review.Rounds[0].Reviewers[0].State != "done" {
		t.Fatal(v)
	}
}
func TestSourceAuthorStatePreservesFailedWriterOnCancel(t *testing.T) {
	v := runtimeRun()
	landAuthorState(&v, agentrun.Slot{Index: 1}, agentrun.SlotState{Kind: agentrun.SlotCancelled})
	if v.Agents[1].State != "error" || *v.Agents[1].Error != "old" {
		t.Fatal(v)
	}
	landAuthorState(&v, agentrun.Slot{Index: 0}, agentrun.SlotState{Kind: agentrun.SlotRetrying})
	if v.Agents[0].State != "pending" || v.Agents[0].Error != nil {
		t.Fatal(v)
	}
	landAuthorState(&v, agentrun.Slot{Kind: agentrun.SummarizerSlot}, agentrun.SlotState{Kind: agentrun.SlotFailed, Error: errors.New("oops")})
	if v.Summarizer.State != "error" || *v.Summarizer.Error != "oops" {
		t.Fatal(v)
	}
	landAuthorState(&v, agentrun.Slot{Kind: agentrun.SummarizerSlot}, agentrun.SlotState{Kind: agentrun.SlotRunning})
	if v.State != "summarizing" || v.Summarizer.State != "running" {
		t.Fatal(v)
	}
}
func TestSourceReviewerAndRevisionStateComposition(t *testing.T) {
	v := runtimeRun()
	landReviewerState(&v, 1, 1, agentrun.SlotState{Kind: agentrun.SlotFailed, Error: errors.New("bad")})
	a := v.Review.Rounds[0].Reviewers[1]
	if a.State != "error" || *a.Error != "bad" || len(a.Findings) != 0 {
		t.Fatal(a)
	}
	landReviewerState(&v, 1, 1, agentrun.SlotState{Kind: agentrun.SlotCancelled})
	a = v.Review.Rounds[0].Reviewers[1]
	if a.State != "cancelled" || a.Error != nil {
		t.Fatal(a)
	}
	landRevisionState(&v, 1, agentrun.SlotState{Kind: agentrun.SlotFailed, Error: errors.New("revision")})
	if v.Review.Rounds[0].Revision.State != "error" || *v.Review.Rounds[0].Revision.Error != "revision" {
		t.Fatal(v)
	}
	landRevisionState(&v, 1, agentrun.SlotState{Kind: agentrun.SlotRetrying})
	if v.Review.Rounds[0].Revision.State != "pending" {
		t.Fatal(v)
	}
}
