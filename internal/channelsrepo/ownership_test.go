package channelsrepo

import (
	"otto/internal/state"
	"testing"
)

func TestIntegrationsOwnsOnlyActualSelectedStore(t *testing.T) {
	repo, _, store := fixture(t)
	_, _, foreign := fixture(t)
	var nilRepo *IntegrationsRepo
	for _, r := range []*IntegrationsRepo{nilRepo, {}, NewIntegrationsRepo(nil)} {
		if r.UsesStore(store) || r.UsesStore(nil) {
			t.Fatal("nil/uninitialized identity accepted")
		}
	}
	if !repo.UsesStore(store) || repo.UsesStore(foreign) || repo.UsesStore(nil) {
		t.Fatal("selected state identity changed")
	}
	copied := *store
	if repo.UsesStore(&copied) {
		t.Fatal("copied state facade treated as same owner")
	}
	empty := &state.Store{}
	if NewIntegrationsRepo(empty).UsesStore(empty) {
		t.Fatal("uninitialized selected state accepted")
	}
}
