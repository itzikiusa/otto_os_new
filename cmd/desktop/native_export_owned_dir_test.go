package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportOwnedDirectoryCanonicalSymlinkAndNonDirRejection(t *testing.T) {
	rawBase := t.TempDir()
	base, err := filepath.EvalSymlinks(rawBase)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	validDir := filepath.Join(base, "owned-dir")
	if err := os.Mkdir(validDir, 0700); err != nil {
		t.Fatalf("mkdir validDir: %v", err)
	}
	if err := nativeExportOwnedDirectory(validDir); err != nil {
		t.Fatalf("nativeExportOwnedDirectory(validDir) unexpected error: %v", err)
	}

	linkDir := filepath.Join(base, "symlink-dir")
	if err := os.Symlink(validDir, linkDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := nativeExportOwnedDirectory(linkDir); err == nil || !strings.Contains(err.Error(), "native export source directory must be canonical") {
		t.Fatalf("expected canonical directory error for symlink, got %v", err)
	}

	regFile := filepath.Join(base, "regular-file")
	if err := os.WriteFile(regFile, []byte("not-a-dir"), 0600); err != nil {
		t.Fatalf("write regFile: %v", err)
	}
	if err := nativeExportOwnedDirectory(regFile); err == nil || !strings.Contains(err.Error(), "native export owned source directory required") {
		t.Fatalf("expected owned directory error for regular file, got %v", err)
	}
}
