package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeExportInstallCapturesRejectsWorkspaceEscapeAndInvalidBlobNames(t *testing.T) {
	t.Run("capture directory escaping root/captures rejected", func(t *testing.T) {
		owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
		captures[0].Capture.Directory = filepath.Join(owner.root, "outside-captures")
		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export capture escaped own workspace") {
			t.Fatalf("expected workspace escape error, got %v", err)
		}
	})

	for _, badBlob := range []string{"0.blob", "../1.blob", "evil.txt", "1.blob/extra", ""} {
		t.Run("invalid blob name "+badBlob, func(t *testing.T) {
			owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
			captures[0].Capture.BlobFiles = []string{badBlob}
			err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
			if err == nil || !strings.Contains(err.Error(), "native export capture blob name invalid") {
				t.Fatalf("expected invalid blob name error for %q, got %v", badBlob, err)
			}
		})
	}
}
