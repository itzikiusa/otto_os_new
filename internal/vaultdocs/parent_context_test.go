package vaultdocs

import (
	"context"
	"otto/internal/core"
	"testing"
	"time"
)

func TestActualParentCancellationFencesRuntimeBeforePropagating(t *testing.T) {
	fixture := newLiveRuntimeFixture(t)
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	service, e := New(parent, fixture.options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(service.Close)
	run := recoveryRun()
	run.ID = core.NewID()
	run.WorkspaceID = fixture.workspace.ID
	run.VaultID = fixture.vault.ID
	if e = service.insertRun(context.Background(), run); e != nil {
		t.Fatal(e)
	}
	ready, finished := make(chan struct{}), make(chan struct{})
	if !service.spawn(func() {
		defer close(finished)
		close(ready)
		<-service.ctx.Done()
		service.withRun(run.ID, func(r *Run) { r.Agents[1].State = "cancelled" })
		service.finishRun(run.ID, "error", runtimeText("parent cancellation is not a provider error"))
		service.finalizeRun(context.Background(), run.ID)
	}) {
		t.Fatal("actual service refused owned worker")
	}
	<-ready
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("parent cancellation did not reach owned service")
	}
	row, e := service.repo.Get(context.Background(), run.ID)
	if e != nil || row == nil {
		t.Fatal(row, e)
	}
	durable, e := RowToRun(*row)
	if e != nil || durable.State != "running" || durable.Agents[1].State != "running" || durable.Error != nil || durable.FinishedAt != nil {
		t.Fatal("host parent cancellation was misreported as a user/provider result", durable, e)
	}
}
