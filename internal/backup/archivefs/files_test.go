package archivefs

import (
	"encoding/base64"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceAssetsExclusiveSymlinksCannotRedirectPublishOrRollback(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	ok, e := Publish(dir, "canvas/scene/canvas.d2", []byte("a -> b"))
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	ok, e = Publish(dir, "canvas/scene/canvas.d2", []byte("replacement"))
	if e != nil || ok {
		t.Fatal(ok, e)
	}
	b, e := os.ReadFile(filepath.Join(dir, "canvas/scene/canvas.d2"))
	if e != nil || string(b) != "a -> b" {
		t.Fatal(e)
	}
	if e = RemoveMatching(dir, "canvas/scene/canvas.d2", Digest([]byte("different"))); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(dir, "canvas/scene/canvas.d2")); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(dir, "linked")); e != nil {
		t.Fatal(e)
	}
	if _, e = Publish(dir, "linked/private", []byte("bad")); e == nil {
		t.Fatal("followed parent")
	}
	if e = RemoveMatching(dir, "linked/private", Digest([]byte("bad"))); e == nil {
		t.Fatal("followed rollback parent")
	}
	if _, e = os.Stat(filepath.Join(outside, "private")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if e = RemoveMatching(dir, "canvas/scene/canvas.d2", Digest([]byte("a -> b"))); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(dir, "canvas/scene/canvas.d2")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	for _, p := range []string{"../escape", "a//b"} {
		if _, e = Relative(p); e == nil {
			t.Fatal(p)
		}
	}
}
func TestSourcePartialPublicationRemovedAndManifestRejectsUnsafeAssets(t *testing.T) {
	dir := t.TempDir()
	if _, e := PublishUsing(dir, "product/partial", func(f *os.File) error {
		if _, e := f.Write([]byte("partial")); e != nil {
			return e
		}
		return errors.New("simulated sync failure")
	}); e == nil {
		t.Fatal("write failure accepted")
	}
	if _, e := os.Stat(filepath.Join(dir, "product/partial")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	owner := "library"
	roots := []Root{{"data-library", "data", &owner}}
	files := []File{{"data-library", "safe.md", Digest([]byte("safe")), base64.StdEncoding.EncodeToString([]byte("safe"))}}
	if e := ValidateFiles(roots, files); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"../escape", "nested/PRIVATE.PEM", "nested/.env.production", "nested/id_ed25519", ".otto-sync/snapshot.json"} {
		files[0].Path = p
		if e := ValidateFiles(roots, files); e == nil {
			t.Fatal(p)
		}
	}
	files[0].Path = "safe.md"
	files[0].SHA256 = Digest([]byte("tampered"))
	if e := ValidateFiles(roots, files); e == nil {
		t.Fatal("bad hash accepted")
	}
}
func TestSourceGitAnchoredParentDoesNotFollowReplacementSymlink(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if e := os.Mkdir(filepath.Join(dir, "child"), 0700); e != nil {
		t.Fatal(e)
	}
	fd, leaf, e := parent(dir, "child/note", false)
	if e != nil {
		t.Fatal(e)
	}
	defer unix.Close(fd)
	if e = os.Rename(filepath.Join(dir, "child"), filepath.Join(dir, "original")); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(dir, "child")); e != nil {
		t.Fatal(e)
	}
	b, e := readAt(fd, leaf)
	if e != nil || b != nil {
		t.Fatal(e)
	}
	if e = GitPublish(dir, "child/note", []byte("secret"), nil); e == nil {
		t.Fatal("replacement parent followed")
	}
	if _, e = os.Stat(filepath.Join(outside, "note")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}
func TestSourceGitStaleLeafAndOversizedFilesRejected(t *testing.T) {
	dir := t.TempDir()
	if e := GitPublish(dir, "note", []byte("first"), nil); e != nil {
		t.Fatal(e)
	}
	old := Digest([]byte("old"))
	if e := GitPublish(dir, "note", []byte("replace"), &old); e == nil {
		t.Fatal("stale write")
	}
	if e := GitRemove(dir, "note", old); e == nil {
		t.Fatal("stale remove")
	}
	b, e := Read(dir, "note")
	if e != nil || string(b) != "first" {
		t.Fatal(e)
	}
	f, e := os.Create(filepath.Join(dir, "large"))
	if e != nil {
		t.Fatal(e)
	}
	e = f.Truncate(MaxFileBytes + 1)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Read(dir, "large"); e == nil {
		t.Fatal("oversize read")
	}
}
func TestSourceStagedFilesMovedWithoutReplacing(t *testing.T) {
	data := t.TempDir()
	stage := filepath.Join(data, "stage")
	if e := os.Mkdir(stage, 0700); e != nil {
		t.Fatal(e)
	}
	for _, v := range [][2]string{{"0", "new"}, {"1", "other"}} {
		if e := os.WriteFile(filepath.Join(stage, v[0]), []byte(v[1]), 0600); e != nil {
			t.Fatal(e)
		}
	}
	supported, wrote, e := PublishRenamed(data, stage, "0", "a/b/f.txt")
	if e != nil || !supported || !wrote {
		t.Fatal(supported, wrote, e)
	}
	b, e := os.ReadFile(filepath.Join(data, "a/b/f.txt"))
	if e != nil || string(b) != "new" {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(stage, "0")); !os.IsNotExist(e) {
		t.Fatal("copied instead of moved", e)
	}
	supported, wrote, e = PublishRenamed(data, stage, "1", "a/b/f.txt")
	if e != nil || !supported || wrote {
		t.Fatal(supported, wrote, e)
	}
	b, _ = os.ReadFile(filepath.Join(data, "a/b/f.txt"))
	if string(b) != "new" {
		t.Fatal("replaced")
	}
	if e = os.Symlink(filepath.Join(data, "a"), filepath.Join(data, "link")); e != nil {
		t.Fatal(e)
	}
	if _, _, e = PublishRenamed(data, stage, "1", "link/f.txt"); e == nil {
		t.Fatal("followed link")
	}
}

func TestSourceDesignBlobsBestEffortAndRestoreByHash(t *testing.T) {
	dir := t.TempDir()
	blobs := filepath.Join(dir, DesignBlobsDir)
	if e := os.MkdirAll(blobs, 0700); e != nil {
		t.Fatal(e)
	}
	version, thumb := []byte("version-bytes"), []byte("thumb-bytes")
	for _, b := range [][]byte{version, thumb} {
		if e := os.WriteFile(filepath.Join(blobs, Digest(b)), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(blobs, ".tmp-partial"), []byte("partial"), 0600); e != nil {
		t.Fatal(e)
	}
	refs := map[string]bool{Digest(version): true, Digest(thumb): true, strings.Repeat("0", 64): true}
	out := []File{}
	excluded := []string{}
	total := 0
	n, e := DesignBlobFiles(dir, refs, &out, &excluded, &total)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	for _, f := range out {
		if f.Root != DesignBlobsRootID || f.Path != f.SHA256 {
			t.Fatal(f)
		}
	}
	if !strings.Contains(strings.Join(excluded, " "), "missing") || total <= 0 {
		t.Fatal(excluded, total)
	}
	out2 := []File{}
	excluded2 := []string{}
	total2 := MaxArchiveBytes - 1
	n, e = DesignBlobFiles(dir, refs, &out2, &excluded2, &total2)
	if e != nil || n != 0 || len(out2) != 0 || total2 != MaxArchiveBytes-1 || !strings.Contains(strings.Join(excluded2, " "), "archive cap") {
		t.Fatal(n, e, excluded2)
	}
	empty := t.TempDir()
	excluded3 := []string{}
	n, e = DesignBlobFiles(empty, refs, &[]File{}, &excluded3, new(int))
	if e != nil || n != 0 || len(excluded3) == 0 {
		t.Fatal(n, e)
	}
	roots := []Root{DesignBlobsRoot()}
	if e = ValidateFiles(roots, out); e != nil {
		t.Fatal(e)
	}
	relative, e := RootRelative(roots[0], "r")
	if e != nil || relative != "design/blobs" {
		t.Fatal(relative, e)
	}
	out[0].Path = "nested/" + out[0].SHA256
	if e = ValidateFiles(roots, out); e == nil {
		t.Fatal("nested design blob accepted")
	}
}
func TestDescriptorWalkNeverExportsRepositoryMetadataOrSecretFiles(t *testing.T) {
	dir := t.TempDir()
	if e := os.Mkdir(filepath.Join(dir, ".otto-sync"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"safe.md", ".env", "secrets.json", "private.KEY", ".otto-sync/manifest.json"} {
		if e := os.WriteFile(filepath.Join(dir, p), []byte("private fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	out := []File{}
	excluded := []string{}
	total := 0
	if e := SourceFiles(Root{ID: "data-library", Kind: "data"}, dir, &out, &excluded, &total); e != nil {
		t.Fatal(e)
	}
	if len(out) != 1 || out[0].Path != "safe.md" || len(excluded) != 3 {
		t.Fatal(out, excluded)
	}
	if e := os.Symlink(filepath.Join(dir, "safe.md"), filepath.Join(dir, "linked")); e != nil {
		t.Fatal(e)
	}
	if e := SourceFiles(Root{ID: "data-library", Kind: "data"}, dir, &[]File{}, &[]string{}, new(int)); e == nil {
		t.Fatal("link accepted")
	}
}
