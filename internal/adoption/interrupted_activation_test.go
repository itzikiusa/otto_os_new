package adoption

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/settings"
	"otto/internal/state"
)

func TestInterruptedActivationRestartReleasesFreshLeasePreservesNewStateAndRejectsOldHandle(t *testing.T) {
	ctx := context.Background()
	f := fixture(t)
	p := prepare(t, f)
	begin(t, p, f.input)
	dataReady(t, p, f.input)
	old, err := p.ActivateNormal(ctx, &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(filepath.Join(p.ProfileDirectory(), validationMarker)); !os.IsNotExist(err) {
		t.Fatal("activation did not transfer inert marker before interrupted normal startup")
	}
	beforeReceipt := p.ReceiptSHA256()
	beforeTargetReceipt := p.journal.TargetReceiptSHA256
	beforeStore := p.journal.StoreUUID
	newValue := json.RawMessage(`{"changedAfterActivation":true}`)
	db, err := state.Open(ctx, filepath.Join(p.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err = settings.New(db).Put(ctx, "interrupted-activation-user-setting", newValue); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	// Neither the original profile nor external selected artifacts may be used
	// to reconstruct this already-imported generation during restart.
	for source := range f.sourceTrees {
		if err = os.Rename(source, source+"-unavailable"); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := LoadPrepared(ctx, f.input.Destination, beforeReceipt)
	if err != nil {
		t.Fatal("interrupted activation could not reload its selected generation:", err)
	}
	if got := status(t, loaded, f.input); got != "data_ready" {
		t.Fatalf("restart status = %q; want data_ready", got)
	}
	if err = loaded.Journal().Begin(ctx, f.input.Generation, f.input.Envelope.SHA256, f.input.TypedPlanSHA256, strings.Repeat("d", 64)); err != nil {
		t.Fatal("fresh UI lease rejected after interrupted activation restart:", err)
	}
	active, err := loaded.ActivateNormal(ctx, &ownerProbe{generation: f.input.Generation})
	if err != nil {
		t.Fatal("fresh normal activation rejected after interrupted restart:", err)
	}
	if err = old.MarkReady(ctx, readyProbe{}); err == nil {
		t.Fatal("previous interrupted activation certified the new attempt")
	}
	if err = active.MarkReady(ctx, readyProbe{fail: true}); err == nil {
		t.Fatal("fresh activation accepted unavailable child readiness")
	}
	if err = active.MarkReady(ctx, readyProbe{}); err != nil {
		t.Fatal(err)
	}
	commit(t, loaded, f.input)
	if got := status(t, loaded, f.input); got != "committed" {
		t.Fatalf("final phase = %q", got)
	}
	if loaded.ReceiptSHA256() != beforeReceipt || loaded.journal.TargetReceiptSHA256 != beforeTargetReceipt || loaded.journal.StoreUUID != beforeStore {
		t.Fatal("restart replaced the selected receipt or existing target-store receipt")
	}
	check, err := state.Open(ctx, filepath.Join(loaded.ProfileDirectory(), "otto.db"))
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := settings.New(check).Get(ctx, "interrupted-activation-user-setting")
	closeErr := check.Close()
	if readErr != nil || closeErr != nil || string(got) != string(newValue) {
		t.Fatal("restart recopied or lost legitimately changed NEW settings")
	}
}
