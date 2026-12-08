package vaultdocs

import (
	"context"
	"otto/internal/agentrun"
	"otto/internal/core"
	"otto/internal/identity"
	"testing"
)

func TestSourceAuthorRetryOnlyRequestedSlotAndClosedLimits(t *testing.T) {
	entry := &runEntry{run: recoveryRun()}
	entry.run.Agents[1].Error = strptr("failed")
	entry.run.Agents[1].State = "error"
	entry.run.Agents[1].SessionID = strptr("old")
	sid, kill, e := activateAuthorRetry(entry, 1)
	if e != nil || sid != nil || kill || entry.run.Agents[1].State != "pending" || entry.run.Agents[1].Error != nil || !entry.retries.IsRequested(1) || entry.run.Agents[0].State != "done" || *entry.run.Agents[1].SessionID != "old" {
		t.Fatal(entry, sid, kill, e)
	}
	entry.retries.Close(1)
	if _, _, e = authorRetryTarget(entry, 1); !runErrorKind(e, core.Conflict) {
		t.Fatal(e)
	}
	entry.run.State = "done"
	if _, _, e = authorRetryTarget(entry, 0); !runErrorKind(e, core.Conflict) {
		t.Fatal(e)
	}
}
func TestSourceReviewerRevisionRetryPreservesPeersAndFindings(t *testing.T) {
	entry := &runEntry{run: recoveryRun()}
	entry.run.State = "reviewing"
	entry.run.Review.CurrentIteration = 1
	entry.run.Review.Rounds[0].Iteration = 1
	entry.run.Review.Rounds[0].Reviewers = []Reviewer{{State: "done", Findings: []Finding{{Summary: "preserve"}}}, {State: "error", SessionID: strptr("failed"), Error: strptr("bad"), Findings: []Finding{{Summary: "old"}}}}
	sid, key, e := activateReviewRetry(entry, 1, func() *uint { x := uint(1); return &x }())
	if e != nil || sid == nil || *sid != "failed" || key != 10011 || !entry.retries.IsRequested(key) || entry.run.Review.Rounds[0].Reviewers[0].Findings[0].Summary != "preserve" || entry.run.Review.Rounds[0].Reviewers[1].State != "pending" || len(entry.run.Review.Rounds[0].Reviewers[1].Findings) != 0 {
		t.Fatal(entry, e)
	}
	entry.retries.Close(key)
	index := uint(1)
	if _, _, _, e = reviewRetryTarget(entry, 1, &index); !runErrorKind(e, core.Conflict) {
		t.Fatal(e)
	}
	entry.run.State = "revising"
	entry.run.Review.Rounds[0].Revision = Revision{State: "error", SessionID: strptr("author"), ChangedPaths: []string{"old.md"}, Error: strptr("bad")}
	sid, key, e = activateReviewRetry(entry, 1, nil)
	if e != nil || key != 20001 || sid == nil || *sid != "author" || entry.run.Review.Rounds[0].Revision.State != "pending" || *entry.run.Review.Rounds[0].Revision.SessionID != "author" || len(entry.run.Review.Rounds[0].Revision.ChangedPaths) != 0 {
		t.Fatal(entry, e)
	}
	if !retryNeedsTermination("pending") || !retryNeedsTermination("running") || retryNeedsTermination("error") {
		t.Fatal("failed sessions must remain live")
	}
	entry.run.State = "summarizing"
	entry.run.Summarizer.State = "running"
	entry.run.Summarizer.SessionID = strptr("sum")
	if sid, kill, e := activateAuthorRetry(entry, agentrun.SummarizerRetryIndex); e != nil || !kill || sid == nil || *sid != "sum" {
		t.Fatal(sid, kill, e)
	}
}
func TestSourceCancelImmediatelyMarksOnlyMovingAndChecksRoleFirst(t *testing.T) {
	s, u := runReadFixture(t)
	v := recoveryRun()
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	if e := s.CancelRun(context.Background(), identity.User{ID: "outsider"}, v.ID); !runErrorKind(e, core.Forbidden) {
		t.Fatal(e)
	}
	flag, _ := s.runControl(v.ID)
	if flag.Load() {
		t.Fatal("unauthorized cancel mutated flag")
	}
	if e := s.CancelRun(context.Background(), u, v.ID); e != nil {
		t.Fatal(e)
	}
	got, _ := s.snapshot(v.ID)
	if !flag.Load() || got.State != "cancelled" || got.Agents[0].State != "done" || got.Agents[1].State != "cancelled" || got.Summarizer.State != "cancelled" || got.Review.State != "cancelled" || got.Review.Outcome == nil || *got.Review.Outcome != "cancelled" || got.Review.Rounds[0].Revision.State != "cancelled" {
		t.Fatal(got)
	}
}
