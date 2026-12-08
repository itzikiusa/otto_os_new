package workflows

import (
	"context"
	"testing"
	"time"
)

func TestReviewCancelIsCanceledAndJoinedBeforeServiceCloseReturns(t *testing.T) {
	s, store, _, _ := workflowService(t)
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "log", Kind: "log"}}})
	awaitWorkflow(t, store, run.ID)
	awaitOwnedExit(t, s, run.ID)
	store.db.Writer.SetMaxOpenConns(1)
	// There are no active drivers: block only the actual Cancel transaction's
	// connection acquisition, independently of workflow execution or the host.
	conn, err := store.db.Writer.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	baseline := store.db.Writer.Stats().WaitCount
	returned := make(chan error, 1)
	go func() { _, err := s.Cancel(context.Background(), run.ID); returned <- err }()
	eventually(t, func() bool { return store.db.Writer.Stats().WaitCount > baseline })
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		conn.Close()
		<-closed
		t.Fatal("Close did not cancel the blocked Cancel operation")
	}
	select {
	case err := <-returned:
		if err == nil {
			t.Fatal("blocked Cancel succeeded across service shutdown")
		}
	case <-time.After(200 * time.Millisecond):
		// Release only the owned fixture connection so the broken operation can
		// settle without leaking a test goroutine or touching a closed store.
		conn.Close()
		<-returned
		t.Fatal("Close returned while Cancel still owned a blocked store operation")
	}
}

func TestReviewClosedServiceRejectsCancelAdmission(t *testing.T) {
	s, _, _, _ := workflowService(t)
	s.Close()
	if _, err := s.Cancel(context.Background(), "missing"); err == nil {
		t.Fatal("closed service still admitted a Cancel store operation")
	}
}
