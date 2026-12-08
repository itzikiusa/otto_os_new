//go:build linux

package vault

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourceWalkKeepsRawDirectoryPathsWhilePublishingLossyNames(t *testing.T) {
	root := t.TempDir()
	raw := string([]byte{'d', 0xff, 0xff})
	if e := os.Mkdir(filepath.Join(root, raw), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, raw, "note.md"), []byte("body"), 0600); e != nil {
		t.Fatal(e)
	}
	w, e := walkWithPolicy(root, scanPolicy(t, root))
	if e != nil || !w.Complete || len(w.Notes) != 1 || w.Notes[0].Rel != "d��/note.md" {
		t.Fatal(w, e)
	}
}
