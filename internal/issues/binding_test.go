package issues

import (
	"otto/internal/state"
	"testing"
)

func TestIssuesRepositoryUsesExactStore(t *testing.T) {
	a, b := new(state.Store), new(state.Store)
	var nilRepo *Repository
	if nilRepo.UsesStore(a) || NewRepository(nil).UsesStore(nil) || NewRepository(a).UsesStore(b) || NewRepository(a).UsesStore(nil) || !NewRepository(a).UsesStore(a) {
		t.Fatal("repository authority identity mismatch")
	}
}
