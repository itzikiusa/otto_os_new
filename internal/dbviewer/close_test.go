package dbviewer

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestServiceCloseFencesAndJoinsRetainedNativeLease(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	r := mustValue(s.resolve(context.Background(), c.ID, "alice", nil, "db_query", false))
	held := r.clone()
	r.release()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if e := s.Close(ctx); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal("unjoined lease reported success", e)
	}
	_, _, e := s.AdmitOperation(context.Background())
	if e == nil {
		t.Fatal("shutdown admission allowed")
	}
	held.release()
	mustOK(t, s.Close(context.Background()))
}
func TestServiceCloseCancelsAndJoinsMultiRunNativeWork(t *testing.T) {
	s, id, peer := queryFixture(t, true)
	start, _, e := s.MultiRunStart(context.Background(), "alice", StartMultiRunRequest{MultiRunSpec: MultiRunSpec{Statement: "GET x", Targets: []MultiRunTarget{{ConnectionID: id}}}, StopOnError: true})
	mustOK(t, e)
	select {
	case <-peer.entered:
	case <-time.After(time.Second):
		t.Fatal("native query not entered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	mustOK(t, s.Close(ctx))
	job := mustValue(s.MultiRunGetSince("alice", false, start.ID, nil))
	if job.Status == "running" {
		t.Fatal("close returned with live job", job)
	}
}
