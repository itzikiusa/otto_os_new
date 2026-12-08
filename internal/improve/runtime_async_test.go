package improve

import (
	"context"
	"testing"
)

func TestAcceptedWorkspaceRunTransfersAdmissionAndDetachesRequest(t *testing.T) {
	t.Parallel()
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e, f := evolveEngine(t, proposalFunc(func(ctx context.Context, _, _, _ string) (Proposal, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return Proposal{}, ctx.Err()
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "owned correction")
	ctx, cancel := context.WithCancel(context.Background())
	row, x := e.queueWorkspaceRun(ctx, f.ws)
	if x != nil || row.ID == "" || row.Trigger != TriggerManual {
		t.Fatal(row, x)
	}
	<-entered
	cancel()
	select {
	case <-canceled:
		t.Fatal("accepted worker retained request cancellation")
	default:
	}
	done := make(chan error, 1)
	go func() { done <- e.Close(context.Background()) }()
	<-canceled
	select {
	case x := <-done:
		t.Fatal("Close returned before accepted producer joined", x)
	default:
	}
	close(release)
	if x := <-done; x != nil {
		t.Fatal(x)
	}
	settled, x := e.repo.getRun(context.Background(), row.ID)
	if x != nil || settled.Status != "failed" {
		t.Fatal(settled, x)
	}
}
func TestQueuedEvolveStatusGatesMatchSourceWithoutInventedArchiveRule(t *testing.T) {
	t.Parallel()
	e, f := evolveEngine(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{RunSummary: "learned"}, nil
	}))
	s := evidenceSession(t, e, f, "agy")
	// Comments mention archived, but the actual source branch only checks status.
	s.Archived = true
	s.Status = "exited"
	if _, x := e.queueSessionEvolve(context.Background(), s); x == nil {
		t.Fatal("exited accepted")
	}
	s.Status = "running"
	row, x := e.queueSessionEvolve(context.Background(), s)
	if x != nil || row.ID == "" {
		t.Fatal(row, x)
	}
	if x = e.Close(context.Background()); x != nil {
		t.Fatal(x)
	}
	if _, x = e.queueWorkspaceRun(context.Background(), f.ws); x == nil {
		t.Fatal("admission after Close")
	}
}
