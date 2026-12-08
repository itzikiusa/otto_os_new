package main

import (
	"context"
	"os"
	"otto/internal/adoption"
	"otto/internal/secrets"
	"path/filepath"
	"strings"
	"testing"
)

func nativePreparationInertFixture(t *testing.T) (adoption.Inputs, nativeExportCaptureOptions) {
	t.Helper()
	options := nativeInventoryFixture(t)
	workspace, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	options.Workspace = workspace
	source, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	native, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	parent, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, directory := range []string{source, native, filepath.Dir(options.Origins)} {
		if e = os.WriteFile(filepath.Join(directory, secrets.ValidationMarker), []byte(secrets.ValidationMarkerContents), 0600); e != nil {
			t.Fatal(e)
		}
	}
	generation := strings.Repeat("a", 64)
	scalar := []byte(`{"generation":"` + generation + `","records":[]}`)
	path := filepath.Join(parent, "envelope.json")
	if e = os.WriteFile(path, scalar, 0600); e != nil {
		t.Fatal(e)
	}
	return adoption.Inputs{Generation: generation, SourceProfile: source, NativeDirectory: native, Destination: filepath.Join(parent, "new-selected"), Envelope: adoption.PinnedFile{Path: path, SHA256: nativeExportDigest(scalar)}, SourceOrigin: "tauri://localhost", TargetOrigin: "wails://wails", OwnerUID: uint32(os.Getuid())}, options
}
func TestNativePrepareSeparateInertBrowserCopyReachesAssetPreflight(t *testing.T) {
	input, options := nativePreparationInertFixture(t)
	marker := filepath.Join(filepath.Dir(options.Origins), secrets.ValidationMarker)
	before, e := os.ReadFile(marker)
	if e != nil {
		t.Fatal(e)
	}
	prepared, owner, e := prepareNativeContinuity(context.Background(), input, options)
	if e == nil || !strings.Contains(e.Error(), "selected asset manifest required") || prepared != nil || owner != nil {
		t.Fatalf("separate inert browser copy refused before real asset boundary: prepared%v owner%v error%v", prepared, owner, e)
	}
	after, readErr := os.ReadFile(marker)
	if readErr != nil || string(before) != string(after) {
		t.Fatal("browser source marker mutated", readErr)
	}
	entries, readErr := os.ReadDir(options.Workspace)
	if readErr != nil || len(entries) != 0 {
		t.Fatal("asset-rejected preparation spawned/allocated native scratch", readErr)
	}
}
func TestNativePrepareRefusesLiveBrowserDirectoryWithoutCopyMarker(t *testing.T) {
	input, options := nativePreparationInertFixture(t)
	if e := os.Remove(filepath.Join(filepath.Dir(options.Origins), secrets.ValidationMarker)); e != nil {
		t.Fatal(e)
	}
	_, owner, e := prepareNativeContinuity(context.Background(), input, options)
	if e == nil || !strings.Contains(e.Error(), "inactive browser copy") || owner != nil {
		t.Fatal("unmarked browser selection did not stop before native pipeline", e)
	}
}
func TestNativePrepareWorkspaceCannotModifyInactiveBrowserCopy(t *testing.T) {
	input, options := nativePreparationInertFixture(t)
	options.Workspace = filepath.Dir(options.Origins)
	_, owner, e := prepareNativeContinuity(context.Background(), input, options)
	if e == nil || !strings.Contains(e.Error(), "workspace overlaps inactive browser copy") || owner != nil {
		t.Fatal("source/browser workspace overlap not rejected before writes", e)
	}
}
