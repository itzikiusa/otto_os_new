//go:build (darwin || linux) && !otto_git_plugin_only

package proof

import (
	"context"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"testing"
)

func TestSourceProofTreeIdentityHashesBinaryModeMissingAndSymlinkBytes(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "binary.dat")
	if err := os.WriteFile(path, []byte{0, 255, 1}, 0600); err != nil {
		t.Fatal(err)
	}
	changes := []gitservice.FileChange{{Path: "binary.dat", Kind: "untracked", Unstaged: true}}
	got := hashProofTree(context.Background(), root, "head-identity", changes)
	if got == nil || *got != "b880147a5bbc9e8e709d2f359ee94319b15a0bc6e5b8cc3d29e2689683ace3ff" {
		t.Fatal(got)
	}
	baseline := *got
	if err := os.WriteFile(path, []byte{0, 255, 2}, 0600); err != nil {
		t.Fatal(err)
	}
	if next := hashProofTree(context.Background(), root, "head-identity", changes); next == nil || *next == baseline {
		t.Fatal("binary bytes not hashed")
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	mode := hashProofTree(context.Background(), root, "head-identity", changes)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if next := hashProofTree(context.Background(), root, "head-identity", changes); mode == nil || next == nil || *mode == *next {
		t.Fatal("mode not hashed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	missing := hashProofTree(context.Background(), root, "head-identity", changes)
	if missing == nil || *missing == baseline {
		t.Fatal("missing state not recorded")
	}
	if err := os.Symlink("target-one", path); err != nil {
		t.Fatal(err)
	}
	first := hashProofTree(context.Background(), root, "head-identity", changes)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target-two", path); err != nil {
		t.Fatal(err)
	}
	second := hashProofTree(context.Background(), root, "head-identity", changes)
	if first == nil || second == nil || *first == *second {
		t.Fatal("symlink target not hashed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if hashProofTree(context.Background(), root, "head-identity", changes) != nil {
		t.Fatal("dirty submodule/directory falsely certified")
	}
}
func TestSourceProofIdentityChangeSerializationAndSort(t *testing.T) {
	changes := []gitservice.FileChange{{Path: "z", Kind: "deleted"}, {Path: "<&\u2028", Kind: "untracked", Unstaged: true}}
	raw, err := proofChangesJSON(changes)
	want := "[{\"path\":\"<&\u2028\",\"orig_path\":null,\"kind\":\"untracked\",\"staged\":false,\"unstaged\":true},{\"path\":\"z\",\"orig_path\":null,\"kind\":\"deleted\",\"staged\":false,\"unstaged\":false}]"
	if err != nil || string(raw) != want {
		t.Fatal(string(raw), err)
	}
	if changes[0].Path != "z" {
		t.Fatal("mutated caller status")
	}
	raw, err = proofChangesJSON(nil)
	if err != nil || string(raw) != "[]" {
		t.Fatal(string(raw), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if hashProofTree(ctx, t.TempDir(), "head", changes) != nil {
		t.Fatal("cancelled identity certified")
	}
}
