package vault

import (
	"os"
	"otto/internal/secretpaths"
	"path/filepath"
	"reflect"
	"testing"
)

func scanPolicy(t *testing.T, root string) *secretpaths.ProtectedSet {
	t.Helper()
	return secretpaths.NewProtectedSet(secretpaths.Env{Home: filepath.Join(root, "home"), DataDir: filepath.Join(root, "state")})
}
func TestSourceWalkHiddenAttachmentsAndSymlinks(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"sub/.git", ".trash", ".obsidian", "node_modules/pkg", "empty", "state", "home/.ssh"} {
		if e := os.MkdirAll(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for path, body := range map[string]string{"a.md": "x", "sub/b.MD": "y", "sub/pic.png": "pic", ".trash/gone.md": "z", ".DS_Store": "m", "node_modules/pkg/a.md": "hidden", "state/leak.md": "secret", "home/.ssh/key.md": "secret", "server.PEM": "secret"} {
		if e := os.WriteFile(filepath.Join(root, path), []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for link, target := range map[string]string{"sub/link.md": "../a.md", "link.png": "sub/pic.png", "linked-dir": "sub"} {
		if e := os.Symlink(target, filepath.Join(root, link)); e != nil {
			t.Fatal(e)
		}
	}
	w, e := walkWithPolicy(root, scanPolicy(t, root))
	if e != nil || !w.Complete {
		t.Fatal(w, e)
	}
	paths := func(v []WalkEntry) []string {
		out := []string{}
		for _, e := range v {
			out = append(out, e.Rel)
		}
		return out
	}
	if !reflect.DeepEqual(paths(w.Notes), []string{"a.md", "sub/b.MD"}) || !reflect.DeepEqual(paths(w.Files), []string{"sub/pic.png"}) {
		t.Fatal(w)
	}
	dirs, e := childDirectories(root, "", scanPolicy(t, root))
	if e != nil || !contains(dirs, "empty") || contains(dirs, "state") || contains(dirs, "linked-dir") {
		t.Fatal(dirs, e)
	}
}
func TestSourceExactFileAndDiff(t *testing.T) {
	root := t.TempDir()
	if e := os.MkdirAll(filepath.Join(root, "Docs"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "Docs/Note.md"), []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("Docs/Note.md", filepath.Join(root, "link.md")); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		path string
		want bool
	}{{"Docs/Note.md", true}, {"Docs/note.md", false}, {"docs/Note.md", false}, {"link.md", false}, {"Docs", false}, {"missing/x.md", false}} {
		got, e := ExactRegularFile(root, tc.path)
		if e != nil || got != tc.want {
			t.Fatal(tc, got, e)
		}
	}
	changed, removed := Diff([]WalkEntry{{"a.md", 5, 100}, {"b.md", 9, 300}}, []Signature{{"a.md", 5, 100}, {"c.md", 1, 1}})
	if !reflect.DeepEqual(changed, []string{"b.md"}) || !reflect.DeepEqual(removed, []string{"c.md"}) {
		t.Fatal(changed, removed)
	}
}
func TestSourceMissingWalkIsIncompleteAndProtectedRootKeepsPrivilege(t *testing.T) {
	root := t.TempDir()
	w, e := walkWithPolicy(filepath.Join(root, "missing"), scanPolicy(t, root))
	if e != nil || w.Complete {
		t.Fatal(w, e)
	}
	state := filepath.Join(root, "state")
	if e = os.MkdirAll(state, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(state, "server.pem"), []byte("private fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	w, e = walkWithPolicy(state, scanPolicy(t, root))
	if e != nil || !w.Complete || len(w.Files) != 1 {
		t.Fatal("source privileged protected-root quirk", w, e)
	}
}
