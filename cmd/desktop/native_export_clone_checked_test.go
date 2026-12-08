package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportCloneCheckedRejectsDigestMismatchWithoutWritingTarget(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "IndexedDB.sqlite3")
	dst := filepath.Join(dir, "cloned.sqlite3")
	payload := []byte("authoritative-idb-payload")
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	err := nativeExportCloneChecked(context.Background(), src, dst, strings.Repeat("0", 64))
	if err == nil || !strings.Contains(err.Error(), "native export capture digest mismatch") {
		t.Fatalf("expected digest mismatch error, got %v", err)
	}
	if _, statErr := os.Lstat(dst); !os.IsNotExist(statErr) {
		t.Fatalf("expected no target file written on digest mismatch, statErr=%v", statErr)
	}
}

func TestNativeExportCloneCheckedCopiesVerifiedPayloadWithPrivateMode(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "IndexedDB.sqlite3")
	dst := filepath.Join(dir, "cloned.sqlite3")
	payload := []byte("verified-idb-sqlite-payload-bytes")
	if err := os.WriteFile(src, payload, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}
	expected := nativeExportDigest(payload)

	if err := nativeExportCloneChecked(context.Background(), src, dst, expected); err != nil {
		t.Fatalf("nativeExportCloneChecked valid copy failed: %v", err)
	}
	copied, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read cloned target: %v", err)
	}
	if string(copied) != string(payload) {
		t.Fatalf("cloned bytes mismatch: got %q, want %q", copied, payload)
	}
	info, err := os.Lstat(dst)
	if err != nil {
		t.Fatalf("lstat cloned target: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("cloned target mode = %04o, want 0600", info.Mode().Perm())
	}
}

func TestNativeExportCloneCheckedRejectsSymlinkSource(t *testing.T) {
	dir := t.TempDir()
	realSrc := filepath.Join(dir, "real.blob")
	if err := os.WriteFile(realSrc, []byte("blob-bytes"), 0600); err != nil {
		t.Fatalf("write realSrc: %v", err)
	}
	linkSrc := filepath.Join(dir, "link.blob")
	if err := os.Symlink(realSrc, linkSrc); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	dst := filepath.Join(dir, "out.blob")
	if err := nativeExportCloneChecked(context.Background(), linkSrc, dst, ""); err == nil {
		t.Fatalf("expected symlink source refusal, got nil")
	}
	if _, statErr := os.Lstat(dst); !os.IsNotExist(statErr) {
		t.Fatalf("expected no target written for symlink source, statErr=%v", statErr)
	}
}
