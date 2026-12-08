package app

import (
	"sync"
	"sync/atomic"
	"testing"
)

type continuityOwnerFixture struct{ revoked atomic.Int32 }

func (o *continuityOwnerFixture) revokeContinuity() { o.revoked.Add(1) }
func TestContinuityLateOwnerCannotSurviveStartupCancellation(t *testing.T) {
	var slot continuityOwnerSlot
	owner := &continuityOwnerFixture{}
	slot.close()
	if slot.publish(owner) {
		t.Fatal("late owner published after cleanup")
	}
	if owner.revoked.Load() != 1 {
		t.Fatal("late owner not revoked")
	}
}
func TestContinuityPublishedOwnerRevokedWhenCancellationWinsAfterPublication(t *testing.T) {
	var slot continuityOwnerSlot
	owner := &continuityOwnerFixture{}
	if !slot.publish(owner) {
		t.Fatal("publication")
	}
	slot.close()
	if owner.revoked.Load() != 1 {
		t.Fatal("published owner escaped cleanup")
	}
}
func TestContinuityOwnerPublicationAndCancellationAreRaceFree(t *testing.T) {
	for i := 0; i < 100; i++ {
		var slot continuityOwnerSlot
		owner := &continuityOwnerFixture{}
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-start; slot.publish(owner) }()
		go func() { defer wg.Done(); <-start; slot.close() }()
		close(start)
		wg.Wait()
		if owner.revoked.Load() != 1 {
			t.Fatal("exact created owner must be revoked", i, owner.revoked.Load())
		}
	}
}
func TestContinuityProfileFenceCannotReleaseOnUnprovedNativeRetirement(t *testing.T) {
	closes := 0
	lease := &continuityProfileLease{closeProfile: func() error { closes++; return nil }}
	lease.started.Store(true)
	defer retainedContinuityLeases.Delete(lease)
	if lease.release() == nil || closes != 0 {
		t.Fatal("unproved shutdown released selected fence")
	}
	if _, held := retainedContinuityLeases.Load(lease); !held {
		t.Fatal("fence lost to finalizer reachability")
	}
}
func TestContinuityProfileFenceClosesBeforeConstructionOrAfterPositiveRetirement(t *testing.T) {
	for _, started := range []bool{false, true} {
		closes := 0
		lease := &continuityProfileLease{closeProfile: func() error { closes++; return nil }}
		lease.started.Store(started)
		if started {
			lease.retired.Store(true)
		}
		if lease.release() != nil || closes != 1 {
			t.Fatal("positive ownership release", started)
		}
	}
}
