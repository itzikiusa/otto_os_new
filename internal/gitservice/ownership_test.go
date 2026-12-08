package gitservice

import (
	"otto/internal/state"
	"testing"
)

func TestStoreUsesExactCapturedStateIdentity(t *testing.T) {
	a, b := &state.Store{}, &state.Store{}
	store := NewStore(a)
	if !store.UsesStore(a) || store.UsesStore(b) || store.UsesStore(nil) {
		t.Fatal("captured state identity mismatch")
	}
	var absent *Store
	if absent.UsesStore(a) || (&Store{}).UsesStore(a) || NewStore(nil).UsesStore(a) || NewStore(nil).UsesStore(nil) {
		t.Fatal("nil/uninitialized authority accepted")
	}
	copied := *store
	if !copied.UsesStore(a) {
		t.Fatal("by-value facade lost captured state identity")
	}
}
