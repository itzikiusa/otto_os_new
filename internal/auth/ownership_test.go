package auth

import (
	"context"
	"path/filepath"
	"testing"

	"otto/internal/state"
)

func TestAuthRepositoryImmutableStoreOwnershipPreservesCache(t *testing.T) {
	repo, store, _, _ := fixture(t)
	other, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	cache := NewCache(true)
	cached := WithCache(store, cache)
	for _, r := range []*Repo{repo, cached} {
		if !r.UsesStore(store) || r.UsesStore(other) || r.UsesStore(nil) {
			t.Fatal("repository ownership mismatch")
		}
	}
	if cached.cache != cache {
		t.Fatal("ownership inspection replaced actual cache")
	}
	var absent *Repo
	if absent.UsesStore(store) {
		t.Fatal("nil repository has authority")
	}
}
