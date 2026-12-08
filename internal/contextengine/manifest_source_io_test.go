package contextengine

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceManifestUTF8ReadPrecedesJSONAndPreservesIOCategory(t *testing.T) {
	d := t.TempDir()
	if e := os.WriteFile(filepath.Join(d, ".otto-managed.json"), []byte{0xff}, 0600); e != nil {
		t.Fatal(e)
	}
	_, e := ReadManifestChecked(d)
	if !errors.Is(e, ErrInvalidData) || e.Error() != "stream did not contain valid UTF-8" {
		t.Fatalf("source read_to_string category/precedence: %v", e)
	}
	if e = os.WriteFile(filepath.Join(d, ".otto-managed.json"), []byte(`{"skills":[`), 0600); e != nil {
		t.Fatal(e)
	}
	_, e = ReadManifestChecked(d)
	if !errors.Is(e, ErrInvalidData) || !strings.HasPrefix(e.Error(), "malformed ") {
		t.Fatal(e)
	}
}
func TestSourceManifestRawSymlinkParentPathsReadAndWriteAtOSResolution(t *testing.T) {
	r := t.TempDir()
	actual := filepath.Join(r, "actual")
	if e := os.MkdirAll(filepath.Join(actual, "child"), 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(r, "link")
	if e := os.Symlink(filepath.Join(actual, "child"), link); e != nil {
		t.Fatal(e)
	}
	raw := link + "/../skills"
	if e := os.MkdirAll(raw, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(actual, "skills/.otto-managed.json"), []byte(`{"skills":["first"]}`), 0600); e != nil {
		t.Fatal(e)
	}
	names, e := ReadManifestChecked(raw)
	if e != nil || !reflect.DeepEqual(names, []string{"first"}) {
		t.Fatalf("source raw read got%v %v", names, e)
	}
	if e = WriteManifest(raw, []string{"second"}); e != nil {
		t.Fatal(e)
	}
	names, e = ReadManifestChecked(filepath.Join(actual, "skills"))
	if e != nil || !reflect.DeepEqual(names, []string{"second"}) {
		t.Fatal(names, e)
	}
	if _, e := os.Stat(filepath.Join(r, "skills")); !os.IsNotExist(e) {
		t.Fatal("lexicallycleanedrootwasused", e)
	}
}
