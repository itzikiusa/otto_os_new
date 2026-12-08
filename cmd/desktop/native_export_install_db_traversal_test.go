package main

import (
	"context"
	"strings"
	"testing"
)

func TestNativeExportInstallCapturesRejectsDatabaseRelativeTraversal(t *testing.T) {
	for _, badRel := range []string{"../escape", "v1/../../escape", ".."} {
		t.Run("DatabaseRelative "+badRel, func(t *testing.T) {
			owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
			captures[0].DatabaseRelative = badRel
			err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
			if err == nil || !strings.Contains(err.Error(), "native export database path escaped owned stage") {
				t.Fatalf("expected stage escape error for DatabaseRelative=%q, got %v", badRel, err)
			}
		})
	}
}
