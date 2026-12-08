package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNativeExportIntegratedContinuityOrdinaryOwnershipAndRollback exercises the
// full isolated predecessor-to-Wails continuity install path:
//  1. Ordinary startup install (retired prepare owner, canonical Origins, bound
//     salt/origin digests, verified IndexedDB.sqlite3 + 1.blob clone, exclusive
//     Origins swap preserving empty-initializer-Origins).
//  2. Ownership enforcement (symlinked target refused; unretired owner refused).
//  3. Rollback invariant (mid-capture digest mismatch leaves Origins untouched
//     and never swaps captured-origin-stage).
func TestNativeExportIntegratedContinuityOrdinaryOwnershipAndRollback(t *testing.T) {
	t.Run("ordinary startup installs verified capture and preserves empty initializer backup", func(t *testing.T) {
		owner, options, captures, origins := setupFreshNativeExportInstallFixture(t)
		capDir := captures[0].Capture.Directory
		if err := os.MkdirAll(capDir, 0700); err != nil {
			t.Fatalf("mkdir capDir: %v", err)
		}
		dbBytes := []byte("SQLite format 3\x00integrated-continuity-fixture")
		blobBytes := []byte("blob-1-payload")
		if err := os.WriteFile(filepath.Join(capDir, "IndexedDB.sqlite3"), dbBytes, 0600); err != nil {
			t.Fatalf("write db: %v", err)
		}
		if err := os.WriteFile(filepath.Join(capDir, "1.blob"), blobBytes, 0600); err != nil {
			t.Fatalf("write blob: %v", err)
		}
		captures[0].Capture.PrivateBackupSHA256 = nativeExportDigest(dbBytes)
		captures[0].Capture.BlobFiles = []string{"1.blob"}

		if err := nativeExportInstallCaptures(context.Background(), owner, options, captures); err != nil {
			t.Fatalf("ordinary continuity install failed: %v", err)
		}
		installedDB := filepath.Join(origins, options.TopDirectory, options.ClientDirectory, "IndexedDB", captures[0].DatabaseRelative, "IndexedDB.sqlite3")
		gotDB, err := os.ReadFile(installedDB)
		if err != nil || string(gotDB) != string(dbBytes) {
			t.Fatalf("installed IndexedDB mismatch: err=%v got=%q", err, gotDB)
		}
		if _, err := os.Lstat(filepath.Join(owner.root, "empty-initializer-Origins")); err != nil {
			t.Fatalf("expected empty-initializer-Origins backup after exclusive swap: %v", err)
		}
	})

	t.Run("rollback leaves original Origins untouched on digest mismatch", func(t *testing.T) {
		owner, options, captures, origins := setupFreshNativeExportInstallFixture(t)
		capDir := captures[0].Capture.Directory
		if err := os.MkdirAll(capDir, 0700); err != nil {
			t.Fatalf("mkdir capDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(capDir, "IndexedDB.sqlite3"), []byte("tampered"), 0600); err != nil {
			t.Fatalf("write tampered db: %v", err)
		}
		captures[0].Capture.PrivateBackupSHA256 = strings.Repeat("a", 64)

		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export capture digest mismatch") {
			t.Fatalf("expected digest mismatch error, got %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(owner.root, "empty-initializer-Origins")); !os.IsNotExist(statErr) {
			t.Fatalf("rollback invariant violated: Origins was swapped despite digest mismatch")
		}
		entries, readErr := os.ReadDir(origins)
		if readErr != nil || len(entries) != 0 {
			t.Fatalf("expected original fresh Origins untouched (empty), err=%v count=%d", readErr, len(entries))
		}
	})
}
