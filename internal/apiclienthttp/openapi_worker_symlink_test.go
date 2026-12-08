package apiclienthttp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"otto/internal/apiclient"
)

func TestValidatedPackageOpenAPIExporterRejectsSymlinkEscapes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixture requires unix")
	}
	outside := t.TempDir()
	outsideBin := filepath.Join(outside, "outside-worker")
	script := "#!/bin/sh\nread _line\nprintf '%s\\n' '{\"version\":1,\"output\":{\"openapi\":\"3.0.3\"}}'\n"
	if err := os.WriteFile(outsideBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	manifestBytes, _ := json.Marshal(map[string]any{
		"schema": 1, "plugin": "api", "host_abi": 1, "worker_protocol": 1,
		"executable": map[string]any{"file": "fake-worker", "sha256": hex.EncodeToString(sum[:])},
	})

	// 1. Symlinked worker binary pointing outside versionDir must be rejected even with matching SHA-256.
	dir1 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir1, "otto-plugin.json"), manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideBin, filepath.Join(dir1, "fake-worker")); err != nil {
		t.Fatal(err)
	}
	exp1 := NewValidatedPackageOpenAPIExporter(dir1, time.Second)
	if _, err := exp1(context.Background(), apiclient.Collection{Name: "Escape"}, nil); err == nil {
		t.Fatal("expected symlinked worker binary to be rejected")
	}

	// 2. Symlinked otto-plugin.json pointing outside versionDir must also be rejected.
	outsideManifest := filepath.Join(outside, "otto-plugin.json")
	if err := os.WriteFile(outsideManifest, manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	dir2 := t.TempDir()
	if err := os.Symlink(outsideManifest, filepath.Join(dir2, "otto-plugin.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "fake-worker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	exp2 := NewValidatedPackageOpenAPIExporter(dir2, time.Second)
	if _, err := exp2(context.Background(), apiclient.Collection{Name: "Escape"}, nil); err == nil {
		t.Fatal("expected symlinked otto-plugin.json to be rejected")
	}
}
