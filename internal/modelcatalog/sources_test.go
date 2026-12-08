package modelcatalog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCapturedProbeProgramUsesOnlyExplicitEnvironment(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "agy")
	if e := os.WriteFile(p, []byte("private not executed"), 0700); e != nil {
		t.Fatal(e)
	}
	got, e := probeProgram([]string{"PATH=" + dir})
	if e != nil || got != p {
		t.Fatal(got, e)
	}
	if _, e = probeProgram([]string{"PATH="}); e == nil {
		t.Fatal("explicit empty PATH discovered installed CLI")
	}
	if _, e = probeProgram([]string{}); e == nil {
		t.Fatal("explicit missing PATH discovered installed CLI")
	}
}
func TestSourceFetchTextCharsetAndBOM(t *testing.T) {
	for _, v := range []struct {
		raw           []byte
		content, want string
	}{{[]byte{0xef, 0xbb, 0xbf, 'x'}, "text/plain", "x"}, {[]byte{'c', 0xe9}, "text/plain; charset=iso-8859-1", "cé"}, {[]byte{0xff, 0xfe, 'a', 0}, "text/plain", "a"}, {[]byte{0xff}, "text/plain; charset=unknown", "�"}} {
		if got := decodeResponseText(v.raw, v.content); got != v.want {
			t.Fatal(v, got)
		}
	}
}

func TestCapturedProbePathPreservesSymlinkParentTraversal(t *testing.T) {
	root, target := t.TempDir(), t.TempDir()
	if e := os.Mkdir(filepath.Join(target, "nested"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(target, "bin"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(target, "bin", "agy"), []byte("private never executed"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(filepath.Join(target, "nested"), filepath.Join(root, "link")); e != nil {
		t.Fatal(e)
	}
	path := root + "/link/../bin"
	got, e := probeProgram([]string{"PATH=" + path})
	if e != nil || got != path+"/agy" {
		t.Fatal("source exec search lexical path changed", got, e)
	}
}
