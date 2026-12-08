package nativebridge

import (
	"context"
	"errors"
	"testing"

	"otto/internal/desktop/bridge"
)

type retryBackgroundOwner struct {
	backgroundOwnerFixture
	failure  error
	failures int
	ready    bool
}

func (o *retryBackgroundOwner) Bind(_ context.Context, target bridge.EventTarget) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.target = target
	o.binds++
	failures := o.failures
	if failures == 0 {
		failures = 1
	}
	if o.binds <= failures {
		o.ready = false
		return o.failure
	}
	o.ready = true
	return nil
}

func (o *retryBackgroundOwner) Snapshot(target bridge.EventTarget) (bridge.WindowBackgroundState, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.ready || o.target != target {
		return bridge.WindowBackgroundState{}, bridge.ErrUnavailable
	}
	return bridge.WindowBackgroundState{Visible: true, Revision: 1}, nil
}

func TestBackgroundAdoptionRetainsFailedBindForDocumentRetryAndHostJoin(t *testing.T) {
	host, target, frame, _ := backgroundHost(t)
	failure := errors.New("first native snapshot unavailable")
	owner := &retryBackgroundOwner{failure: failure}
	accepted, err := host.AdoptPrimaryBackground(context.Background(), target, owner)
	if !accepted || !errors.Is(err, failure) {
		t.Fatalf("failed bind did not transfer ownership: accepted=%v err=%v", accepted, err)
	}
	owner.mu.Lock()
	closes := owner.closes
	owner.mu.Unlock()
	if closes != 0 {
		t.Fatal("adopted owner closed before document retry")
	}
	replacement, err := host.documentReady(frame)
	if err != nil {
		t.Fatal(err)
	}
	frame.Generation = replacement.Generation
	if response := backgroundRequest(host, frame); response.Error != nil {
		t.Fatalf("accepted failed bind could not recover on actual documentReady: %s", *response.Error)
	}
	owner.mu.Lock()
	binds, closes, current := owner.binds, owner.closes, owner.target
	owner.mu.Unlock()
	if binds != 2 || closes != 0 || current != replacement {
		t.Fatalf("wrong recovered ownership: binds=%d closes=%d target=%#v", binds, closes, current)
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	owner.mu.Lock()
	closes = owner.closes
	owner.mu.Unlock()
	if closes != 1 {
		t.Fatalf("Host did not own the only eventual join: closes=%d", closes)
	}
}

func TestBackgroundAdoptionUnavailableRebindKeepsNativeDocumentUsableAndRetryable(t *testing.T) {
	host, target, frame, _ := backgroundHost(t)
	owner := &retryBackgroundOwner{failure: bridge.ErrUnavailable, failures: 2}
	accepted, err := host.AdoptPrimaryBackground(context.Background(), target, owner)
	if !accepted || !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatalf("initial ownership failure: %v %v", accepted, err)
	}
	replacement, err := host.documentReady(frame)
	if err != nil {
		t.Fatalf("optional background denied legitimate native document: %v", err)
	}
	frame.Generation = replacement.Generation
	if !host.authorized(frame) {
		t.Fatal("background unavailability revoked actual document authority")
	}
	if response := backgroundRequest(host, frame); response.Error == nil {
		t.Fatal("unavailable native snapshot fabricated visible state")
	}
	recovered, err := host.documentReady(frame)
	if err != nil {
		t.Fatal(err)
	}
	frame.Generation = recovered.Generation
	if response := backgroundRequest(host, frame); response.Error != nil {
		t.Fatalf("later real document retry failed: %s", *response.Error)
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestBackgroundAdoptionRejectionsGuaranteeNoNativeBindOrOwnershipTransfer(t *testing.T) {
	host, target, _, _ := backgroundHost(t)
	defer host.Close(context.Background())
	bar, err := host.register(2, "otto-bar", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	owner := &backgroundOwnerFixture{}
	accepted, err := host.AdoptPrimaryBackground(context.Background(), bar, owner)
	if accepted || !errors.Is(err, bridge.ErrUnauthorized) || owner.binds != 0 || owner.closes != 0 {
		t.Fatalf("rejected role borrowed/retired owner: accepted=%v err=%v binds=%d closes=%d", accepted, err, owner.binds, owner.closes)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	accepted, err = host.AdoptPrimaryBackground(ctx, target, owner)
	if accepted || !errors.Is(err, context.Canceled) || owner.binds != 0 {
		t.Fatalf("canceled admission borrowed owner: accepted=%v err=%v binds=%d", accepted, err, owner.binds)
	}
	accepted, err = host.AdoptPrimaryBackground(context.Background(), target, owner)
	if !accepted || err != nil {
		t.Fatalf("valid primary was not adopted: %v %v", accepted, err)
	}
	rejected := &backgroundOwnerFixture{}
	accepted, err = host.AdoptPrimaryBackground(context.Background(), target, rejected)
	if accepted || !errors.Is(err, bridge.ErrUnavailable) || rejected.binds != 0 || rejected.closes != 0 {
		t.Fatal("duplicate admission entered or retired the rejected owner")
	}
	if owner.closes != 0 {
		t.Fatal("duplicate admission retired the already adopted owner")
	}
}
