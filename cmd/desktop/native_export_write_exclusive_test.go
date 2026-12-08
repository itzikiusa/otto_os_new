package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeExportWriteExclusiveCreatesPrivateFileAndRefusesExistingOrSymlink(t *testing.T) {
	dir := t.TempDir()

	target := filepath.Join(dir, "fresh.json")
	want := []byte(`{"ok":true}`)
	if err := nativeExportWriteExclusive(target, want, 0600); err != nil {
		t.Fatalf("nativeExportWriteExclusive(fresh) failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("written content = %q, want %q", got, want)
	}
	info, err := os.Lstat(target)
	if err != nil {
		t.Fatalf("lstat target: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("target mode = %04o, want 0600", info.Mode().Perm())
	}

	// Existing file must be refused (O_EXCL) and original contents preserved
	if err := nativeExportWriteExclusive(target, []byte("overwrite"), 0600); err == nil {
		t.Fatalf("expected O_EXCL error writing over existing file, got nil")
	}
	after, err := os.ReadFile(target)
	if err != nil || string(after) != string(want) {
		t.Fatalf("existing file mutated after refused write: err=%v content=%q", err, after)
	}

	// Symlink (even dangling) must be refused (O_EXCL|O_NOFOLLOW) and target not created
	outside := filepath.Join(dir, "outside-dangling")
	link := filepath.Join(dir, "link-target")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := nativeExportWriteExclusive(link, []byte("through-link"), 0600); err == nil {
		t.Fatalf("expected O_EXCL|O_NOFOLLOW error writing through symlink, got nil")
	}
	if _, statErr := os.Lstat(outside); !os.IsNotExist(statErr) {
		t.Fatalf("expected symlink target %s not created, statErr=%v", outside, statErr)
	}
}
