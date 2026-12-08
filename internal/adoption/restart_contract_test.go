package adoption

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCommittedRestartRequiresFreshReadinessWithoutOldImport(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	loaded, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	active, err := loaded.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if err = active.MarkReady(context.Background(), readyProbe{fail: true}); err == nil {
		t.Fatal("committed restart accepted missing actual new child")
	}
	if err = active.MarkReady(context.Background(), readyProbe{}); err != nil {
		t.Fatal("committed restart could not attest fresh actual child/peer")
	}
	if status(t, loaded, f.input) != "committed" {
		t.Fatal("restart reset completed import")
	}
}
func TestCommittedRestartRejectsLostAdoptionMarker(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	finish(t, p, f.input)
	if err := os.Remove(filepath.Join(p.ProfileDirectory(), ActivationMarker)); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256()); err == nil {
		t.Fatal("committed restart exposed normal selection without mandatory adoption marker")
	}
}
func TestInterruptedActivationInvalidatesOldReadyHandle(t *testing.T) {
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	old, err := p.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPrepared(context.Background(), f.input.Destination, p.ReceiptSHA256())
	if err != nil {
		t.Fatal(err)
	}
	begin(t, loaded, f.input)
	active, err := loaded.ActivateNormal(context.Background(), &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if err = old.MarkReady(context.Background(), readyProbe{}); err == nil {
		t.Fatal("stale activation certified replacement actual child")
	}
	if err = active.MarkReady(context.Background(), readyProbe{}); err != nil {
		t.Fatal(err)
	}
	commit(t, loaded, f.input)
}
