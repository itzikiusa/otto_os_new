package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"otto/internal/desktop/profilestore"
)

func TestContinuityOuterEntryKeepsSameProfileLeaseThroughOriginalDaemonJoin(t *testing.T) {
	selected, root := continuityTransferredProfile(t)
	d := newTestDaemon()
	d.announce()
	joining, allowJoin := make(chan struct{}), make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(allowJoin)
		}
	}()
	d.run = func(ctx context.Context) error { <-ctx.Done(); close(joining); <-allowJoin; return nil }
	shell := testShell{run: func(ctx context.Context, b Boot) error {
		_, lease, owner, err := enterContinuityProfile(ctx, b.Continuity)
		if err != nil || owner || lease != selected.profileLease {
			t.Error("nested shell did not borrow original outer profile lease", owner, err)
		}
		if lease == nil {
			return errors.New("missing shared owner")
		}
		lease.started.Store(true)
		lease.retired.Store(true)
		return finishContinuityProfile(lease, owner, nil)
	}}
	result := make(chan error, 1)
	go func() {
		result <- Run(context.Background(), Options{Continuity: selected, Daemon: d, Shell: shell, Assets: testAssets})
	}()
	wait(t, joining)
	if selected.Profile.Validate() != nil {
		t.Error("inner native completion closed profile before original daemon joined")
	}
	if next, err := profilestore.Open(root); err == nil {
		next.Close()
		t.Error("real profile lock released while original daemon join held")
	}
	// Unrelated reentry cannot acquire or close the still-held original owner.
	if _, _, _, err := enterContinuityProfile(context.Background(), selected); err == nil {
		t.Error("unrelated entry borrowed another original owner")
	}
	if selected.Profile.Validate() != nil {
		t.Error("rejected reentry closed original owner")
	}
	close(allowJoin)
	released = true
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("outer entry did not finish after original daemon join")
	}
	continuityRequireTransferredProfileReleased(t, selected, root)
}

func TestContinuityOuterEntryCannotCloseSameProfileRetainedByNestedNativeBorrower(t *testing.T) {
	selected, root := continuityTransferredProfile(t)
	d := newTestDaemon()
	d.announce()
	var borrowed *continuityProfileLease
	shellErr := errors.New("private fixture native retirement is unproved")
	shell := testShell{run: func(ctx context.Context, b Boot) error {
		_, lease, owner, err := enterContinuityProfile(ctx, b.Continuity)
		if err != nil || owner || lease != selected.profileLease {
			t.Error("nested owner was independent", owner, err)
		}
		borrowed = lease
		if lease == nil {
			return errors.New("missing shared owner")
		}
		lease.started.Store(true)
		return finishContinuityProfile(lease, owner, shellErr)
	}}
	err := Run(context.Background(), Options{Continuity: selected, Daemon: d, Shell: shell, Assets: testAssets})
	if !errors.Is(err, shellErr) {
		t.Error("original borrower failure lost", err)
	}
	wait(t, d.stopped)
	if borrowed == nil {
		t.Fatal("no shared native borrower")
	}
	defer retainedContinuityLeases.Delete(borrowed)
	if _, held := retainedContinuityLeases.Load(borrowed); !held {
		t.Error("outer owner lost strong original lease retention")
	}
	if next, err := profilestore.Open(root); err == nil {
		next.Close()
		t.Error("outer release bypassed unproved inner retirement fence")
	}
	if err := selected.Profile.Validate(); err != nil {
		t.Error("retained original profile lost live descriptors", err)
	}
	// Only this fixture now proves its inert borrower retired; no native process
	// exists. Production may only make this transition from actual join receipts.
	borrowed.retired.Store(true)
	if err := borrowed.release(); err != nil {
		t.Fatal(err)
	}
	continuityRequireTransferredProfileReleased(t, selected, root)
}
