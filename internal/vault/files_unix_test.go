//go:build darwin || linux

package vault

import (
	"context"
	"golang.org/x/sys/unix"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceHeldParentCannotBeRedirectedByPathSwap(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if e := os.Mkdir(filepath.Join(root, "dir"), 0700); e != nil {
		t.Fatal(e)
	}
	fd, name, e := textParent(root, "dir/file.txt")
	if e != nil {
		t.Fatal(e)
	}
	defer unix.Close(fd)
	if e = os.Rename(filepath.Join(root, "dir"), filepath.Join(root, "moved")); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(root, "dir")); e != nil {
		t.Fatal(e)
	}
	if e = atomicReplaceAt(fd, name, []byte("held capability")); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(outside, "file.txt")); !os.IsNotExist(e) {
		t.Fatal("outside mutated", e)
	}
	raw, e := os.ReadFile(filepath.Join(root, "moved/file.txt"))
	if e != nil || string(raw) != "held capability" {
		t.Fatal(string(raw), e)
	}
	if _, _, e = textParent(root, "dir/other.txt"); e == nil {
		t.Fatal("followed swapped parent")
	}
	if e = os.Symlink(filepath.Join(root, "moved/file.txt"), filepath.Join(root, "moved/link.txt")); e != nil {
		t.Fatal(e)
	}
	if _, e = textFileBytes(context.Background(), fd, "link.txt"); e == nil {
		t.Fatal("followed final link")
	}
}

func TestSourceHeldFileTimestampRetainsNanosAndSaturatesEachOperation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "time.md")
	if err := os.WriteFile(path, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1_700_000_000, 123_456_789)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	parent, name, err := textParent(root, "time.md")
	if err != nil {
		t.Fatal(err)
	}
	defer closeFD(parent)
	_, actual, err := writtenMetadata(parent, name, "fixture stat")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || actual != info.ModTime().UnixNano() {
		t.Fatal(actual, info, err)
	}
	for _, tc := range []struct{ sec, nsec, want int64 }{{-1, 1, -999_999_999}, {9_223_372_037, 0, math.MaxInt64}, {-9_223_372_037, 1, math.MinInt64 + 1}, {9_223_372_036, 999_999_999, math.MaxInt64}} {
		if got := writtenMtime(tc.sec, tc.nsec); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
