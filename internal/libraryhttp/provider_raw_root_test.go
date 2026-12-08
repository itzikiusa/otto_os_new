package libraryhttp

import (
	"os"
	"otto/internal/contextengine"
	"path/filepath"
	"testing"
)

func TestSourceProviderLibraryRetainsRawSymlinkParentHome(t *testing.T) {
	f := setup(t)
	actual := t.TempDir()
	if e := os.MkdirAll(filepath.Join(actual, "child"), 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(t.TempDir(), "link")
	if e := os.Symlink(filepath.Join(actual, "child"), link); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(actual, ".claude")
	writeFixture(t, filepath.Join(root, "skills/raw/SKILL.md"), "---\nname: raw\ndescription: private source path fixture\n---\nreal target\n")
	if contextengine.NewLibrary(root).GetSkill("raw") == nil {
		t.Fatal("positive control missing")
	}
	f.env["HOME"] = link + "/.."
	f.as("reader")
	w := call(f, "GET", "/api/v1/library/provider-skills/claude/raw", "", "")
	mustCode(t, w, 200)
}
