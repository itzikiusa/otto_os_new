package personalagentsrepo

import (
	"context"
	"sync"
	"testing"
)

func TestFinishRunCompetingWritersPreserveFirstTerminalStatus(t *testing.T) {
	_, r := privateRepo(t)
	ctx := context.Background()
	a := newTestAgent(t, r)
	run, err := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: a.WorkspaceID, Trigger: "manual"})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	// Deterministic first-cancel then late-worker overwrite attempt
	cancelReason := "stopped from Otto before it finished"
	if err := r.FinishRun(ctx, run.ID, FinishAgentRun{Status: "canceled", Error: &cancelReason, Attempts: 1}); err != nil {
		t.Fatalf("cancel finish: %v", err)
	}
	latePath := "/tmp/late.md"
	lateRel := "late.md"
	if err := r.FinishRun(ctx, run.ID, FinishAgentRun{Status: "ok", Summary: "late", ReportPath: &latePath, ReportRel: &lateRel, Attempts: 2}); err != nil {
		t.Fatalf("late ok finish: %v", err)
	}
	got, err := r.GetRun(ctx, run.ID)
	if err != nil || got.Status != "canceled" || got.ReportPath != nil || got.Summary != "" {
		t.Fatalf("terminal canceled run was mutated by late writer: %+v err=%v", got, err)
	}

	// Competing concurrent writers on a second run: exactly one terminal state wins and stays immutable.
	run2, err := r.CreateRun(ctx, NewAgentRun{AgentID: a.ID, WorkspaceID: a.WorkspaceID, Trigger: "manual"})
	if err != nil {
		t.Fatalf("create run2: %v", err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_ = r.FinishRun(ctx, run2.ID, FinishAgentRun{Status: "canceled", Error: &cancelReason, Attempts: 1})
	}()
	go func() {
		defer wg.Done()
		<-start
		_ = r.FinishRun(ctx, run2.ID, FinishAgentRun{Status: "ok", Summary: "done", ReportPath: &latePath, ReportRel: &lateRel, Attempts: 1})
	}()
	close(start)
	wg.Wait()
	got2, err := r.GetRun(ctx, run2.ID)
	if err != nil || (got2.Status != "canceled" && got2.Status != "ok") {
		t.Fatalf("unexpected run2 status: %+v err=%v", got2, err)
	}
	// A third trailing writer must never overwrite whichever terminal state won.
	errMsg := "trailing error"
	_ = r.FinishRun(ctx, run2.ID, FinishAgentRun{Status: "error", Error: &errMsg, Attempts: 3})
	got2After, err := r.GetRun(ctx, run2.ID)
	if err != nil || got2After.Status != got2.Status || got2After.Attempts != got2.Attempts {
		t.Fatalf("trailing writer mutated winner: before=%+v after=%+v err=%v", got2, got2After, err)
	}
}
