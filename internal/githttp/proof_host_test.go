package githttp

import (
	"context"
	"path/filepath"
	"testing"

	"otto/internal/events"
	"otto/internal/proof"
	"otto/internal/state"
)

func TestBindProofHostRequiresSameActualStoreAndPreservesPointer(t *testing.T) {
	db, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	other, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	bus, err := events.NewBus(8)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	service, err := proof.New(proof.Options{Store: db, Events: bus})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := BindProofHost(db, service)
	if err != nil || bound != service {
		t.Fatal("borrowed proof identity changed", bound, err)
	}
	if _, err := BindProofHost(other, service); err == nil {
		t.Fatal("mixed-store proof authority accepted")
	}
	if _, err := BindProofHost(nil, service); err == nil {
		t.Fatal("nil store accepted")
	}
	if _, err := BindProofHost(db, nil); err == nil {
		t.Fatal("nil proof accepted")
	}
}
