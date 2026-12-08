//go:build unix

package sessionmanager

import (
	"context"
	"os"
	"otto/internal/core"
	"path/filepath"
	"testing"
)

func TestRefinementReceiptPreservesSharedProductParentCreationMode(t *testing.T) {
	m, _, _, ws := fixture(t)
	control := filepath.Join(m.options.DataDir, "source-mode-control")
	if e := os.Mkdir(control, 0777); e != nil {
		t.Fatal(e)
	}
	expected, e := os.Stat(control)
	if e != nil {
		t.Fatal(e)
	}
	b := RefinementRootBinding{WorkspaceID: ws.ID, StoryID: "story", ThreadID: core.NewID(), WorkID: core.NewID()}
	if e = m.RecordRefinementRoot(context.Background(), b); e != nil {
		t.Fatal(e)
	}
	actual, e := os.Stat(filepath.Join(m.options.DataDir, "product"))
	if e != nil {
		t.Fatal(e)
	}
	if actual.Mode().Perm() != expected.Mode().Perm() {
		t.Fatalf("shared Product parent mode %o, source create_dir_all mode %o", actual.Mode().Perm(), expected.Mode().Perm())
	}
	private, e := os.Stat(filepath.Join(m.options.DataDir, "product", "refinement-authority"))
	if e != nil || private.Mode().Perm() != 0700 {
		t.Fatal("authority directory not private", private, e)
	}
}
