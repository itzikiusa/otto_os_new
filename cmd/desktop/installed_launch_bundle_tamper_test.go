package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledStartupRejectsSingleByteAssetTamperBeforeSupervisor(t *testing.T) {
	f := launchFixture(t)
	manifestPath := installedBundleManifestPath(f.input.Executable)
	if err := os.WriteFile(manifestPath, f.input.Manifest, 0644); err != nil {
		t.Fatal(err)
	}
	// Baseline un-tampered bundle must prepare cleanly.
	plan, err := prepareInstalledStartup(context.Background(), f.input)
	if err != nil {
		t.Fatalf("clean schema-1 bundle rejected: %v", err)
	}
	if raw, ok := plan.Assets("assets/app-12345678.js"); !ok || len(raw) == 0 {
		t.Fatal("clean recorded JS asset unavailable")
	}

	// Single-byte tamper on bundled ui/index.html must fail closed before supervisor creation.
	indexPath := filepath.Join(filepath.Dir(f.input.Executable), "..", "Resources", "ui", "index.html")
	origIndex, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), origIndex...)
	tampered[0] ^= 0x01
	if err := os.WriteFile(indexPath, tampered, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareInstalledStartup(context.Background(), f.input); err == nil {
		t.Fatal("single-byte ui/index.html tamper accepted by prepareInstalledStartup")
	}
	if err := os.WriteFile(indexPath, origIndex, 0644); err != nil {
		t.Fatal(err)
	}

	// Single-byte tamper on recorded JS asset must fail readInstalledAsset digest check.
	jsPath := filepath.Join(filepath.Dir(f.input.Executable), "..", "Resources", "ui", "assets", "app-12345678.js")
	origJS, err := os.ReadFile(jsPath)
	if err != nil {
		t.Fatal(err)
	}
	tamperedJS := append([]byte(nil), origJS...)
	tamperedJS[len(tamperedJS)-1] ^= 0x01
	if err := os.WriteFile(jsPath, tamperedJS, 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := plan.Assets("assets/app-12345678.js"); ok {
		t.Fatal("single-byte JS asset tamper bypassed readInstalledAsset SHA256 check")
	}
}
