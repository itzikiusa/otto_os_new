package workspaces

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestWorkspaceRepositoryUsesStoreObservesExactInitializedOwner(t *testing.T) {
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
	r := New(a)
	var absent *Repo
	uninitialized := &state.Store{}
	alias := &state.Store{Reader: a.Reader, Writer: a.Writer}
	if !r.UsesStore(a) || r.UsesStore(b) || r.UsesStore(nil) || r.UsesStore(alias) || absent.UsesStore(a) || New(uninitialized).UsesStore(uninitialized) {
		t.Fatal("incorrect repository identity")
	}
}
