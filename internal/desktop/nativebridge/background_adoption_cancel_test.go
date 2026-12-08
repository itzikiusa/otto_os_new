package nativebridge

import (
	"context"
	"errors"
	"testing"

	"otto/internal/desktop/bridge"
)

type cancelAfterBackgroundBorrow struct {
	backgroundOwnerFixture
	cancel context.CancelFunc
}

func (o *cancelAfterBackgroundBorrow) Bind(ctx context.Context, target bridge.EventTarget) error {
	o.cancel()
	return o.backgroundOwnerFixture.Bind(ctx, target)
}

func TestBackgroundAdoptionParentCancellationAfterBorrowRetainsHostOwnership(t *testing.T) {
	host, target, _, _ := backgroundHost(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := &cancelAfterBackgroundBorrow{cancel: cancel}
	accepted, err := host.AdoptPrimaryBackground(ctx, target, owner)
	if !accepted || !errors.Is(err, context.Canceled) {
		t.Fatalf("borrowed owner cancellation lost transfer/error: accepted=%v err=%v", accepted, err)
	}
	if owner.binds != 1 || owner.closes != 0 {
		t.Fatal("parent cancellation discarded the Host-owned worker")
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if owner.closes != 1 {
		t.Fatalf("Host did not join canceled-parent owner: %d", owner.closes)
	}
}
