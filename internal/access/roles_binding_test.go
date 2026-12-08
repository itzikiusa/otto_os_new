package access

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestRoleCheckerUsesStoreObservesActualAuthority(t *testing.T) {
	ctx := context.Background()
	a, e := state.Open(ctx, filepath.Join(t.TempDir(), "a.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := state.Open(ctx, filepath.Join(t.TempDir(), "b.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	var absent *RoleChecker
	empty := &state.Store{}
	r := NewRoleChecker(a)
	if !r.UsesStore(a) || r.UsesStore(b) || r.UsesStore(nil) || absent.UsesStore(a) || NewRoleChecker(empty).UsesStore(empty) {
		t.Fatal("foreign role authority")
	}
}
