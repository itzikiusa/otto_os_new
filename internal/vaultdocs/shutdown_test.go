package vaultdocs

import (
	"context"
	"testing"
)

func TestSourceHostShutdownLeavesUnfinishedForRestartRecovery(t *testing.T) {
	s := registryFixture(t)
	v := recoveryRun()
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	ready := make(chan struct{})
	if !s.spawn(func() {
		close(ready)
		<-s.ctx.Done()
		s.withRun(v.ID, func(r *Run) { r.Agents[1].State = "cancelled" })
		s.finishRun(v.ID, "error", strptr("summarizer failed: context canceled"))
		s.finalizeRun(context.Background(), v.ID)
	}) {
		t.Fatal("worker rejected")
	}
	<-ready
	s.Close()
	row, e := s.repo.Get(context.Background(), v.ID)
	if e != nil || row == nil || row.State != "running" {
		t.Fatal("host shutdown misreported as a user/runtime result", row, e)
	}
	run, e := RowToRun(*row)
	if e != nil || run.Agents[1].State != "running" || run.FinishedAt != nil || run.Error != nil {
		t.Fatal(run, e)
	}
	recovered, e := s.repo.PersistInterruptedRow(context.Background(), row)
	if e != nil || recovered == nil || recovered.State != "interrupted" || recovered.Agents[1].State != "interrupted" {
		t.Fatal(recovered, e)
	}
}
