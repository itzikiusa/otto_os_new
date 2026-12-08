package automation

import (
	"context"
	"encoding/json"
	"otto/internal/channels"
	"otto/internal/reportdelivery"
	"otto/internal/secrets"
	"otto/internal/workflows"
	"testing"
)

// Source resume_workflow_handoff reattaches every captured destination through
// complete_run_with. No integration is configured: delivery fails locally and
// must not turn a completed child into an execution failure or replay the child.
func TestParityRecoveryConfiguredDeliveryReattachesDestination(t *testing.T) {
	s, o := scheduledServiceFixture(t)
	ctx := context.Background()
	delivery, err := reportdelivery.New(ctx, reportdelivery.Options{Store: o.Tasks.store, Secrets: secrets.NewFileStore(t.TempDir()), Transports: channels.NewTransports(channels.TransportOptions{})})
	must(t, err)
	defer delivery.Close()
	s.o.Delivery = delivery
	input := DefaultScheduledTask("ws", "recovered destination")
	input.CreatedBy = pointer("owner")
	input.Kind = "workflow"
	input.Destination = json.RawMessage(`{"type":"slack"}`)
	task, err := o.Tasks.Create(ctx, input)
	must(t, err)
	parent, err := o.Tasks.AdmitRun(ctx, task, "schedule")
	must(t, err)
	wfRepo := workflows.NewStore(o.Tasks.store)
	wf, err := wfRepo.Create(ctx, "ws", "completed child", "", "", workflows.Graph{}, "owner")
	must(t, err)
	child, err := o.Tasks.AdmitWorkflowHandoff(ctx, parent.ID, wf.ID, "ws", json.RawMessage(`{}`))
	must(t, err)
	_, err = wfRepo.UpdateRun(ctx, child.ID, workflows.RunSuccess, []workflows.NodeRunState{}, nil, true)
	must(t, err)
	_, reattached, err := s.ReapInterrupted(ctx)
	must(t, err)
	if reattached != 1 {
		row, readErr := o.Tasks.GetRun(ctx, parent.ID)
		must(t, readErr)
		t.Fatalf("configured delivery must retain the existing workflow waiter: reattached=%d row=%+v", reattached, row)
	}
	row := waitRun(t, o.Tasks, parent.ID, "ok")
	if row.ReportPath == nil || row.WorkflowRunID == nil || *row.WorkflowRunID != child.ID {
		t.Fatalf("recovery must persist the original child's report: %+v", row)
	}
	after, err := o.Tasks.Get(ctx, task.ID)
	must(t, err)
	if after.LastRunAt == nil {
		t.Fatal("recovered schedule occurrence was never settled")
	}
	var count int
	must(t, o.Tasks.store.Reader.QueryRow(`SELECT COUNT(*) FROM workflow_runs`).Scan(&count))
	if count != 1 {
		t.Fatalf("replayed child: %d", count)
	}
}
