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

func TestValidatedPackageOpenAPIExporterNegotiatesSHAAndDeclinesMismatch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test fixture requires unix")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-worker")
	script := "#!/bin/sh\nread _line\nprintf '%s\\n' '{\"version\":1,\"output\":{\"openapi\":\"3.0.3\",\"info\":{\"title\":\"Orders\",\"version\":\"1.0.0\"},\"paths\":{}}}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	manifest, _ := json.Marshal(map[string]any{
		"schema": 1, "plugin": "api", "host_abi": 1, "worker_protocol": 1,
		"executable": map[string]any{"file": "fake-worker", "sha256": hex.EncodeToString(sum[:])},
	})
	if err := os.WriteFile(filepath.Join(dir, "otto-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}

	exp := NewValidatedPackageOpenAPIExporter(dir, time.Second)
	doc, err := exp(context.Background(), apiclient.Collection{Name: "Orders"}, nil)
	if err != nil || doc == nil || doc["openapi"] != "3.0.3" {
		t.Fatalf("expected validated worker OpenAPI 3.0.3 export, err=%v doc=%v", err, doc)
	}

	// Tampering binary must decline cleanly (SHA mismatch -> caller falls back to native export).
	if err := os.WriteFile(bin, []byte(script+"#tampered\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := exp(context.Background(), apiclient.Collection{Name: "Orders"}, nil); err == nil {
		t.Fatal("expected tampered worker binary to be rejected")
	}
}

func TestValidatedPackageOpenAPIExporterUsesEmptyEnvNoDaemonInheritance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell test fixture requires unix")
	}
	// Synthetic non-secret markers only; worker checks presence (${VAR+x}) and never echoes values.
	t.Setenv("OTTO_TEST_DAEMON_SYNTHETIC_ENV", "synthetic-presence-marker")
	t.Setenv("OTTO_TEST_SYNTHETIC_MARKER_B", "synthetic-presence-marker-b")

	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-worker-env-check")
	script := "#!/bin/sh\n" +
		"read _line\n" +
		"if [ -n \"${OTTO_TEST_DAEMON_SYNTHETIC_ENV+x}\" ] || [ -n \"${OTTO_TEST_SYNTHETIC_MARKER_B+x}\" ]; then\n" +
		"  printf '%s\\n' '{\"version\":1,\"output\":{\"openapi\":\"3.0.3\",\"info\":{\"title\":\"env-leaked\",\"version\":\"1.0.0\"},\"paths\":{}}}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"printf '%s\\n' '{\"version\":1,\"output\":{\"openapi\":\"3.0.3\",\"info\":{\"title\":\"env-isolated\",\"version\":\"1.0.0\"},\"paths\":{}}}'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(script))
	manifest, _ := json.Marshal(map[string]any{
		"schema": 1, "plugin": "api", "host_abi": 1, "worker_protocol": 1,
		"executable": map[string]any{"file": "fake-worker-env-check", "sha256": hex.EncodeToString(sum[:])},
	})
	if err := os.WriteFile(filepath.Join(dir, "otto-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}

	exp := NewValidatedPackageOpenAPIExporter(dir, time.Second)
	doc, err := exp(context.Background(), apiclient.Collection{Name: "Orders"}, nil)
	if err != nil || doc == nil || doc["openapi"] != "3.0.3" {
		t.Fatalf("expected validated worker OpenAPI 3.0.3 export under empty env, err=%v doc=%v", err, doc)
	}
	info, ok := doc["info"].(map[string]any)
	if !ok || info["title"] != "env-isolated" {
		t.Fatalf("expected worker to run with empty env (title=env-isolated), got info=%v", doc["info"])
	}
}
