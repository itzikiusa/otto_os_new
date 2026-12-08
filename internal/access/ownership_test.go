package access

import (
	"path/filepath"
	"testing"

	"otto/internal/auth"
	"otto/internal/state"
)

func TestGrantsRepositoryImmutableStoreOwnershipPreservesWrappers(t *testing.T) {
	store, ctx := fixture(t)
	other, err := state.Open(ctx, filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	cache := NewGrantCache()
	repo := NewGrantsRepo(store).WithCache(cache).WithInvalidator(auth.NoopGrantsInvalidator{})
	if !repo.UsesStore(store) || repo.UsesStore(other) || repo.UsesStore(nil) || repo.cache != cache {
		t.Fatal("ownership inspection changed borrowed Store/cache")
	}
	var absent *GrantsRepo
	if absent.UsesStore(store) {
		t.Fatal("nil repository has authority")
	}
}
