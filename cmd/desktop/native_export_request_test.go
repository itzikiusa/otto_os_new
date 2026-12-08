package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nativeRequestFixture(t *testing.T) (string, nativeExportRequest) {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	request := nativeExportRequest{Version: 1, Operation: "prepare", Root: root, Nonce: "11111111-2222-4333-8444-555555555555", BundleIdentifier: "com.otto.nativecontinuity.11111111-2222-4333-8444-555555555555", StoreUUID: "22222222-3333-4444-8555-666666666666", ExecutableSHA256: strings.Repeat("a", 64), AssetManifestSHA256: strings.Repeat("b", 64)}
	path := filepath.Join(root, "request-prepare.json")
	nativeWriteRequest(t, path, request)
	return path, request
}
func nativeWriteRequest(t *testing.T, path string, request nativeExportRequest) {
	t.Helper()
	raw, e := json.Marshal(request)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, raw, 0600); e != nil {
		t.Fatal(e)
	}
}
func TestNativeExportRequestLoadsOnlyExplicitOwnedCanonicalSelection(t *testing.T) {
	path, want := nativeRequestFixture(t)
	got, e := loadNativeExportRequest(context.Background(), path)
	if e != nil || got != want {
		t.Fatal("exact host selection lost", e)
	}
}
func TestNativeExportRequestRejectsConfusedNamespaceAndAuthority(t *testing.T) {
	for _, kind := range []string{"version", "operation", "root", "nonce", "bundle", "store", "executable", "manifest", "mode", "symlink", "unknown-field"} {
		t.Run(kind, func(t *testing.T) {
			path, request := nativeRequestFixture(t)
			switch kind {
			case "version":
				request.Version = 2
			case "operation":
				request.Operation = "import"
			case "root":
				request.Root = t.TempDir()
			case "nonce":
				request.Nonce = "bad"
			case "bundle":
				request.BundleIdentifier = "com.other.app"
			case "store":
				request.StoreUUID = request.Nonce
			case "executable":
				request.ExecutableSHA256 = "bad"
			case "manifest":
				request.AssetManifestSHA256 = ""
			}
			nativeWriteRequest(t, path, request)
			if kind == "mode" {
				if e := os.Chmod(path, 0644); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "symlink" {
				old := path
				path = filepath.Join(filepath.Dir(path), "alias.json")
				if e := os.Symlink(old, path); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "unknown-field" {
				raw, e := os.ReadFile(path)
				if e != nil {
					t.Fatal(e)
				}
				raw = append(raw[:len(raw)-1], []byte(`,"renderer_path":"/other"}`)...)
				if e = os.WriteFile(path, raw, 0600); e != nil {
					t.Fatal(e)
				}
			}
			if _, e := loadNativeExportRequest(context.Background(), path); e == nil {
				t.Fatal("unowned/confused request accepted", kind)
			}
		})
	}
}
func TestNativeExportRequestCancellationAndRelativePathCannotStartNative(t *testing.T) {
	path, _ := nativeRequestFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := loadNativeExportRequest(ctx, path); e == nil {
		t.Fatal("canceled request accepted")
	}
	if _, e := loadNativeExportRequest(nil, path); e == nil {
		t.Fatal("nil lifetime accepted")
	}
	if _, e := loadNativeExportRequest(context.Background(), "relative.json"); e == nil {
		t.Fatal("relative request accepted")
	}
}
