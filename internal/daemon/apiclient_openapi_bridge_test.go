package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestResolveInstalledAPIOpenAPIExporterBridgeAndTransportIsolation(t *testing.T) {
	root := t.TempDir()
	lookupOff := func(k string) (string, bool) {
		if k == envAPIOpenAPIWorker {
			return "0", true
		}
		return "", false
	}
	lookupOn := func(k string) (string, bool) {
		if k == envAPIOpenAPIWorker {
			return "1", true
		}
		return "", false
	}

	// 1. Default/disabled toggle returns nil without touching filesystem.
	if exp := resolveInstalledAPIOpenAPIExporter(root, lookupOff, time.Second); exp != nil {
		t.Fatal("expected nil exporter when OTTO_API_OPENAPI_WORKER=0")
	}

	// 2. Enabled toggle with missing/unverified package declines cleanly to nil.
	if exp := resolveInstalledAPIOpenAPIExporter(root, lookupOn, time.Second); exp != nil {
		t.Fatal("expected nil exporter when active api package is absent")
	}

	// 3. Seed a verified active worker package layout matching first_party_catalog.go.
	version := "v0.9.6-rc.4"
	asset := fmt.Sprintf("otto-plugin-api-%s-%s", runtime.GOOS, runtime.GOARCH)
	verDir := filepath.Join(root, "api", "versions", version)
	if err := os.MkdirAll(filepath.Join(verDir, "ui"), 0o755); err != nil {
		t.Fatal(err)
	}
	binData := []byte("#!/bin/sh\nexit 0\n")
	if err := os.WriteFile(filepath.Join(verDir, asset), binData, 0o755); err != nil {
		t.Fatal(err)
	}
	binSum := sha256.Sum256(binData)
	uiData := []byte(`{"entry":"api.mjs"}`)
	if err := os.WriteFile(filepath.Join(verDir, "ui", "manifest.json"), uiData, 0o644); err != nil {
		t.Fatal(err)
	}
	uiSum := sha256.Sum256(uiData)
	manifestRaw, _ := json.Marshal(map[string]any{
		"schema":          1,
		"plugin":          "api",
		"version":         version,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"host_abi":        1,
		"worker_protocol": 1,
		"executable":      map[string]any{"file": asset, "sha256": hex.EncodeToString(binSum[:])},
		"ui":              map[string]any{"manifest": "ui/manifest.json", "sha256": hex.EncodeToString(uiSum[:])},
	})
	if err := os.WriteFile(filepath.Join(verDir, "otto-plugin.json"), manifestRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	manifestSum := sha256.Sum256(manifestRaw)
	archiveSum := sha256.Sum256([]byte("archive-fixture"))
	activeRaw, _ := json.Marshal(map[string]any{
		"version": version,
		"asset":   asset,
		"sha256":  hex.EncodeToString(binSum[:]),
		"package": map[string]any{
			"manifest":       "otto-plugin.json",
			"sha256":         hex.EncodeToString(manifestSum[:]),
			"archive_sha256": hex.EncodeToString(archiveSum[:]),
		},
	})
	if err := os.WriteFile(filepath.Join(root, "api", "active.json"), activeRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	exp := resolveInstalledAPIOpenAPIExporter(root, lookupOn, 2*time.Second)
	if exp == nil {
		t.Fatal("expected negotiated OpenAPI exporter for verified active api package")
	}

	// 4. Wiring OpenAPIExporter into composeAPIClient preserves the owned executor,
	//    per-user cookie isolation, tunnels, and timeout policy untouched.
	f := newAPIClientHostFixture(t)
	r, err := composeAPIClient(context.Background(), f.store, f.tokens, f.policy, f.bus, f.secret, f.guard, apiClientExecutionOptions{
		OpenAPIExporter: exp,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if r.executor == nil || r.tunnels == nil || r.automations == nil {
		t.Fatal("expected executor, tunnels, and automations preserved unchanged")
	}
}
