package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportSourceDigestRejectsSymlinkAndDirectory(t *testing.T) {
	dir := t.TempDir()
	realFile := filepath.Join(dir, "capture.sqlite3")
	payload := []byte("sqlite-capture-fixture-bytes")
	if err := os.WriteFile(realFile, payload, 0600); err != nil {
		t.Fatalf("write realFile: %v", err)
	}

	got, err := nativeExportSourceDigest(context.Background(), realFile)
	if err != nil {
		t.Fatalf("nativeExportSourceDigest(regular) unexpected error: %v", err)
	}
	if want := nativeExportDigest(payload); got != want {
		t.Fatalf("digest mismatch: got %s, want %s", got, want)
	}

	link := filepath.Join(dir, "capture-link.sqlite3")
	if err := os.Symlink(realFile, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := nativeExportSourceDigest(context.Background(), link); err == nil {
		t.Fatalf("expected O_NOFOLLOW error for symlink %s, got nil", link)
	}

	if _, err := nativeExportSourceDigest(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "native export regular capture file required") {
		t.Fatalf("expected regular file error for directory, got %v", err)
	}
}

func TestNativeExportSourceDigestRejectsCanceledContext(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "capture.sqlite3")
	if err := os.WriteFile(p, []byte("non-empty-payload"), 0600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := nativeExportSourceDigest(ctx, p); err == nil {
		t.Fatalf("expected canceled context error, got nil")
	}
}

func TestNativeExportReadSourceRejectsSymlinkAndOversizedFile(t *testing.T) {
	dir := t.TempDir()
	realFile := filepath.Join(dir, "salt")
	if err := os.WriteFile(realFile, []byte("0123456789abcdef"), 0600); err != nil {
		t.Fatalf("write salt: %v", err)
	}
	link := filepath.Join(dir, "salt-link")
	if err := os.Symlink(realFile, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := nativeExportReadSource(context.Background(), link, 64); err == nil {
		t.Fatalf("expected O_NOFOLLOW error on symlink read, got nil")
	}
	if _, err := nativeExportReadSource(context.Background(), realFile, 4); err == nil || !strings.Contains(err.Error(), "native export regular bounded source required") {
		t.Fatalf("expected bounded source error for oversized file, got %v", err)
	}
}
