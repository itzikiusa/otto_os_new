package app

import (
	"context"
	"errors"
	"testing"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
)

type cancelAcceptedBackgroundAdopter struct{ cancel context.CancelFunc }

func (a cancelAcceptedBackgroundAdopter) AdoptPrimaryBackground(context.Context, bridge.EventTarget, nativebridge.PrimaryBackgroundOwner) (bool, error) {
	a.cancel()
	return true, nil
}

func TestBackgroundHandoffAcceptedParentCancellationNeverCallerCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := &handoffOwnerFixture{}
	diagnostics := 0
	err := handoffPrimaryBackground(ctx, cancelAcceptedBackgroundAdopter{cancel: cancel}, bridge.EventTarget{ViewID: 1, Generation: 1}, owner, func(error) { diagnostics++ })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("genuine canceled startup was hidden: %v", err)
	}
	if owner.closes.Load() != 0 || diagnostics != 0 {
		t.Fatal("accepted cancellation closed Host-owned worker or became a cosmetic diagnostic")
	}
}
