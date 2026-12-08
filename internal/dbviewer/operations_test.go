package dbviewer

import (
	"context"
	"testing"
	"time"
)

func TestOperationAdmissionCancellationAndRetainedLeaseJoin(t *testing.T) {
	owner := newOperationOwner()
	ctx, lease, e := owner.admit(context.Background())
	mustOK(t, e)
	retained := lease.retain()
	done := owner.closeAdmission()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("admitted operation not canceled")
	}
	_, _, e = owner.admit(context.Background())
	if e == nil {
		t.Fatal("closed admission allowed work")
	}
	lease.release()
	select {
	case <-done:
		t.Fatal("shutdown ignored cloned native lease")
	default:
	}
	retained.release()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("last operation not joined")
	}
	retained.release()
}
func TestOperationAlreadyCancelledCallerDoesNotAdmit(t *testing.T) {
	owner := newOperationOwner()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, e := owner.admit(ctx)
	if e == nil {
		t.Fatal("canceled caller admitted")
	}
	select {
	case <-owner.closeAdmission():
	case <-time.After(time.Second):
		t.Fatal("canceled admission retained work")
	}
}
