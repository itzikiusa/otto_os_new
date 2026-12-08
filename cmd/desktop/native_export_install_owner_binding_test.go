package main

import (
	"context"
	"strings"
	"testing"
)

func TestNativeExportInstallCapturesRejectsUnretiredOwnerAndMismatchedBinding(t *testing.T) {
	t.Run("closed owner rejected", func(t *testing.T) {
		owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
		owner.closed = true
		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export initializer original owner not retired") {
			t.Fatalf("expected unretired owner error when closed=true, got %v", err)
		}
	})

	t.Run("OriginalJoined false rejected", func(t *testing.T) {
		owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
		owner.phaseReceipts[0].OriginalJoined = false
		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export initializer original owner not retired") {
			t.Fatalf("expected unretired owner error when OriginalJoined=false, got %v", err)
		}
	})

	t.Run("wrong phase operation rejected", func(t *testing.T) {
		owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
		owner.phaseReceipts[0].Operation = "capture"
		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export initializer original owner not retired") {
			t.Fatalf("expected unretired owner error for non-prepare receipt, got %v", err)
		}
	})

	t.Run("wrong source origin rejected", func(t *testing.T) {
		owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
		captures[0].SourceOrigin = "https://evil.example"
		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export source origin binding changed") {
			t.Fatalf("expected origin binding error for non-tauri origin, got %v", err)
		}
	})

	t.Run("mismatched salt digest rejected", func(t *testing.T) {
		owner, options, captures, _ := setupFreshNativeExportInstallFixture(t)
		captures[0].SaltSHA256 = strings.Repeat("f", 64)
		err := nativeExportInstallCaptures(context.Background(), owner, options, captures)
		if err == nil || !strings.Contains(err.Error(), "native export source origin binding changed") {
			t.Fatalf("expected origin binding error for salt digest mismatch, got %v", err)
		}
	})
}
