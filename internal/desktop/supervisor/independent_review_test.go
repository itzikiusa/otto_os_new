package supervisor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIndependentBundleSiblingPreservesSymlinkParentTraversal(t *testing.T) {
	f := newFixtureSupervisor(t, "fixture")
	_ = associatedBundle(t, f)
	physical := filepath.Join(f.root, "bundle", "deep")
	if err := os.Mkdir(physical, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(f.root, "alias")
	if err := os.Symlink(physical, link); err != nil {
		t.Fatal(err)
	}
	desktop := link + "/../Otto"
	if _, err := os.Stat(desktop); err != nil {
		t.Fatal("private source-style executable path invalid", err)
	}
	b, err := AssociateBundle(desktop, f.options.Artifacts)
	if err != nil {
		t.Fatal("source parent().join(ottod) lost OS symlink/.. resolution", err)
	}
	if b.DaemonPath() != link+"/../ottod" {
		t.Fatal("captured sibling path was lexically cleaned", b.DaemonPath())
	}
	if err := b.Verify(); err != nil {
		t.Fatal(err)
	}
}
