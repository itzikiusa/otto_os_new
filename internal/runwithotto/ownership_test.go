//go:build !otto_git_plugin_only

package runwithotto

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestActualRuntimeUsesOnlySelectedStore(t *testing.T) {
	r, _ := completeRunFixture(t, filepath.Join(t.TempDir(), "must-not-execute"))
	db := r.o.Service.o.Store
	if !r.UsesStore(db) || !r.o.Service.UsesStore(db) {
		t.Fatal("actual selected store not identified")
	}
	foreign, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "foreign.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	if r.UsesStore(foreign) || r.UsesStore(nil) || r.o.Service.UsesStore(foreign) || (&Runtime{}).UsesStore(db) || (*Runtime)(nil).UsesStore(db) || (*Service)(nil).UsesStore(db) {
		t.Fatal("foreign or uninitialized owner accepted")
	}
}
