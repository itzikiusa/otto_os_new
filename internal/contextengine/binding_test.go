package contextengine

import (
	"path/filepath"
	"testing"
)

func TestUsesLibraryRequiresExactNonNilAuthority(t *testing.T) {
	library := NewLibrary(t.TempDir())
	other := NewLibrary(library.Root)
	engine, e := New(Options{Library: library, ContextRoot: filepath.Join(t.TempDir(), "context"), Env: func(string) (string, bool) { return "", false }})
	if e != nil {
		t.Fatal(e)
	}
	if !engine.UsesLibrary(library) || engine.UsesLibrary(other) || engine.UsesLibrary(nil) || (*Engine)(nil).UsesLibrary(library) || (&Engine{}).UsesLibrary(library) {
		t.Fatal("context library identity")
	}
}
