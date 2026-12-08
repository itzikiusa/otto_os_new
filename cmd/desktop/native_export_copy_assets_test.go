package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportCopySelectedAssetsRejectsRelativeSymlinkAndDigestMismatch(t *testing.T) {
	rawBase := t.TempDir()
	base, err := filepath.EvalSymlinks(rawBase)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	root := filepath.Join(base, "out")
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0700); err != nil {
		t.Fatalf("mkdir out/assets: %v", err)
	}

	t.Run("non-absolute source rejected", func(t *testing.T) {
		err := nativeExportCopySelectedAssets(context.Background(), "relative/assets", root, strings.Repeat("a", 64))
		if err == nil || !strings.Contains(err.Error(), "native export selected assets require absolute directory") {
			t.Fatalf("expected absolute directory error, got %v", err)
		}
	})

	t.Run("symlinked source root rejected", func(t *testing.T) {
		realSrc := filepath.Join(base, "real-src")
		if err := os.MkdirAll(realSrc, 0700); err != nil {
			t.Fatalf("mkdir realSrc: %v", err)
		}
		linkSrc := filepath.Join(base, "link-src")
		if err := os.Symlink(realSrc, linkSrc); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err := nativeExportCopySelectedAssets(context.Background(), linkSrc, root, strings.Repeat("a", 64))
		if err == nil || !strings.Contains(err.Error(), "native export selected assets require canonical directory") {
			t.Fatalf("expected canonical directory error for symlink source, got %v", err)
		}
	})

	t.Run("manifest digest mismatch rejected", func(t *testing.T) {
		src := filepath.Join(base, "canonical-src")
		if err := os.MkdirAll(src, 0700); err != nil {
			t.Fatalf("mkdir src: %v", err)
		}
		if err := os.WriteFile(filepath.Join(src, "manifest.json"), []byte(`{"files":[]}`), 0600); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
		err := nativeExportCopySelectedAssets(context.Background(), src, root, strings.Repeat("0", 64))
		if err == nil || !strings.Contains(err.Error(), "native export source manifest changed") {
			t.Fatalf("expected manifest digest mismatch error, got %v", err)
		}
	})
}
