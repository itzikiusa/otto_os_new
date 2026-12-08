package main

import (
	"context"
	"os"
	"otto/internal/adoption"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportInsideRejectsTraversalAndSiblingPrefix(t *testing.T) {
	base := filepath.Join(t.TempDir(), "captures")
	cases := []struct {
		name   string
		child  string
		expect bool
	}{
		{"direct child", filepath.Join(base, "db1"), true},
		{"nested child", filepath.Join(base, "a", "b", "IndexedDB.sqlite3"), true},
		{"exact parent", base, true},
		{"parent traversal", filepath.Join(base, "..", "escape"), false},
		{"deep traversal", filepath.Join(base, "a", "..", "..", "escape"), false},
		{"sibling prefix spoof", base + "-evil", false},
		{"sibling prefix child", filepath.Join(base+"-evil", "db1"), false},
		{"root escape", string(os.PathSeparator), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := nativeExportInside(tc.child, base); got != tc.expect {
				t.Fatalf("nativeExportInside(%q, %q) = %v, want %v", tc.child, base, got, tc.expect)
			}
		})
	}
}

func setupFreshNativeExportInstallFixture(t *testing.T) (*nativeExportOwner, nativeExportCaptureOptions, []adoption.BoundIndexedDBCaptureResult, string) {
	t.Helper()
	rawRoot := t.TempDir()
	root, err := filepath.EvalSymlinks(rawRoot)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", rawRoot, err)
	}
	bundleID := "ai.otto.desktop.test"
	storeUUID := "11111111-2222-4333-8444-555555555555"
	topDir := "top_origin_dir"
	clientDir := "client_origin_dir"

	origins := filepath.Join(root, "home", "Library", "WebKit", bundleID, "WebsiteDataStore", storeUUID, "Origins")
	if err := os.MkdirAll(origins, 0700); err != nil {
		t.Fatalf("mkdir origins: %v", err)
	}

	srcOrigins := filepath.Join(root, "source-origins")
	srcOriginDir := filepath.Join(srcOrigins, topDir, clientDir)
	if err := os.MkdirAll(srcOriginDir, 0700); err != nil {
		t.Fatalf("mkdir source origins: %v", err)
	}
	salt := []byte("fixture-salt-bytes")
	originMeta := []byte("fixture-origin-metadata")
	if err := os.WriteFile(filepath.Join(srcOrigins, "salt"), salt, 0600); err != nil {
		t.Fatalf("write salt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcOriginDir, "origin"), originMeta, 0600); err != nil {
		t.Fatalf("write origin: %v", err)
	}

	owner := &nativeExportOwner{
		root: root,
		request: nativeExportRequest{
			BundleIdentifier: bundleID,
			StoreUUID:        storeUUID,
		},
		phaseReceipts: []nativeExportPhaseReceipt{{
			Operation:      "prepare",
			OriginalJoined: true,
		}},
	}
	options := nativeExportCaptureOptions{
		Origins:         srcOrigins,
		TopDirectory:    topDir,
		ClientDirectory: clientDir,
	}
	captures := []adoption.BoundIndexedDBCaptureResult{{
		OriginBindingVerified: true,
		SourceOrigin:          "tauri://localhost",
		SaltSHA256:            nativeExportDigest(salt),
		OriginMetadataSHA256:  nativeExportDigest(originMeta),
		DatabaseRelative:      "v1/test_db",
		Capture: adoption.IndexedDBCaptureResult{
			Directory: filepath.Join(root, "captures", "cap1"),
		},
	}}
	return owner, options, captures, origins
}

func TestNativeExportInstallCapturesRefusesSymlinkInsideOrigins(t *testing.T) {
	owner, options, captures, origins := setupFreshNativeExportInstallFixture(t)
	outside := filepath.Join(owner.root, "outside-target")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(origins, "salt")); err != nil {
		t.Fatalf("symlink salt: %v", err)
	}

	err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
	if err == nil || !strings.Contains(err.Error(), "native export fresh target metadata unsafe") {
		t.Fatalf("expected unsafe metadata error for symlink inside Origins, got %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(owner.root, "captured-origin-stage")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no captured-origin-stage after symlink refusal, statErr=%v", statErr)
	}
}

func TestNativeExportInstallCapturesRefusesUnexpectedDataFileInsideOrigins(t *testing.T) {
	owner, options, captures, origins := setupFreshNativeExportInstallFixture(t)
	if err := os.WriteFile(filepath.Join(origins, "unexpected.sqlite3"), []byte("prior-history"), 0600); err != nil {
		t.Fatalf("write unexpected file: %v", err)
	}

	err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
	if err == nil || !strings.Contains(err.Error(), "native export target contains data before install") {
		t.Fatalf("expected prior-data refusal, got %v", err)
	}
}
