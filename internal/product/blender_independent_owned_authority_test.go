package product

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestIndependentBlenderLostChildWaitAuthorityNeverSignalsOrReaps(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		observed := error(syscall.ECHILD)
		if wrapped {
			observed = fmt.Errorf("native observation: %w", observed)
		}
		stopped, waited := 0, 0
		e := blenderWaitOwned(context.Background(), func() (bool, error) { return false, observed }, func() error { stopped++; return nil }, func() error { waited++; return nil })
		if !errors.Is(e, syscall.ECHILD) || stopped != 0 || waited != 0 {
			t.Fatalf("lost original wait authority must not target numeric group or claim soleWait: err=%v stop=%d wait=%d wrapped=%v", e, stopped, waited, wrapped)
		}
	}
}
func TestIndependentBlenderLocatePreservesPATHSymlinkDotDot(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if e := os.MkdirAll(filepath.Join(target, "deep"), 0700); e != nil {
		t.Fatal(e)
	}
	alias := filepath.Join(root, "alias")
	if e := os.Symlink(filepath.Join(target, "deep"), alias); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(target, "blender"), []byte("private detection fixture never executed"), 0600); e != nil {
		t.Fatal(e)
	}
	path := alias + "/.."
	got := (BlenderPaths{SearchPath: &path}).Locate()
	want := path + "/blender"
	if got == nil || *got != want {
		t.Fatalf("source PATH Path::join must preserve OS symlink/dotdot semantics got=%v want=%q", got, want)
	}
}
