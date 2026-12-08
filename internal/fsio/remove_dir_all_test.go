package fsio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveDirAllPreservesSourceRegularRoot(t *testing.T) {
	p := filepath.Join(t.TempDir(), "root")
	if e := os.WriteFile(p, []byte("kept"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := RemoveDirAll(p); e == nil {
		t.Fatal("regular root accepted")
	}
	if b, e := os.ReadFile(p); e != nil || string(b) != "kept" {
		t.Fatal(string(b), e)
	}
}
