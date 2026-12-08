package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/desktop/ownedchild"
	"path/filepath"
)

type nativeExportResult struct {
	ExecutableSHA256           string `json:"executable_sha256"`
	AssetManifestSHA256        string `json:"asset_manifest_sha256"`
	Version                    int    `json:"version"`
	OK                         bool   `json:"ok"`
	Operation                  string `json:"operation"`
	Nonce                      string `json:"nonce"`
	StoreUUID                  string `json:"store_uuid"`
	BundleIdentifier           string `json:"bundle_identifier"`
	ProcessName                string `json:"process_name"`
	LibraryDirectory           string `json:"library_directory"`
	Reason                     string `json:"reason"`
	EphemeralBootstrapVerified bool   `json:"ephemeral_bootstrap_verified"`
	ActualViewStoreVerified    bool   `json:"actual_view_store_verified"`
	SelectedUUIDAbsent         bool   `json:"selected_uuid_absent"`
	SourceProfileBooted        bool   `json:"source_profile_booted"`
	DefaultStoreAccessed       bool   `json:"default_store_accessed"`
	SnapshotJSON               string `json:"snapshot_json,omitempty"`
}

func runNativeExportChild(ctx context.Context, path string, stdout, stderr io.Writer) int {
	request, e := loadNativeExportRequest(ctx, path)
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native export request:", e)
		return 1
	}
	if e = nativeExportValidateChildContext(ctx, request); e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native export request context:", e)
		return 1
	}
	if _, e = os.Lstat(filepath.Join(request.Root, "result-"+request.Operation+".json")); !os.IsNotExist(e) {
		fmt.Fprintln(stderr, "otto-desktop: native export result path must be fresh")
		return 1
	}
	assets, e := nativeExportLoadAssets(ctx, request)
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native export selected assets:", e)
		return 1
	}
	raw, e := json.Marshal(request)
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native export request encoding failed")
		return 1
	}
	code, e := nativeExportRunActual(ctx, raw, assets)
	if e != nil || code != 0 {
		fmt.Fprintln(stderr, "otto-desktop: native export operation failed")
		return 1
	}
	if _, e = nativeExportReadResult(ctx, request); e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native export result:", e)
		return 1
	}
	// Never print draft text, source records or the full native payload.
	fmt.Fprintln(stdout, `{"native_export_operation_completed":true}`)
	return 0
}
func nativeExportValidateChildContext(ctx context.Context, request nativeExportRequest) error {
	home := filepath.Join(request.Root, "home")
	for _, directory := range []string{home, filepath.Join(request.Root, "tmp")} {
		if _, e := nativeExportPrivateInfo(directory, true); e != nil {
			return e
		}
	}
	if os.Getenv("HOME") != home || os.Getenv("CFFIXED_USER_HOME") != home {
		return errors.New("native export requires selected private HOME")
	}
	selected := filepath.Join(request.Root, "NativeExport.app", "Contents", "MacOS", "otto-desktop")
	actual, e := os.Executable()
	if e != nil {
		return e
	}
	actual, e = filepath.EvalSymlinks(actual)
	if e != nil || actual != selected {
		return errors.New("native export requires original selected self executable")
	}
	artifact, e := ownedchild.CaptureArtifact(ctx, actual)
	if e != nil {
		return e
	}
	if artifact.SHA256 != request.ExecutableSHA256 {
		return errors.New("native export finished executable changed")
	}
	return nil
}
func nativeExportReadResult(ctx context.Context, request nativeExportRequest) (nativeExportResult, error) {
	var result nativeExportResult
	raw, e := nativeExportReadPrivate(ctx, filepath.Join(request.Root, "result-"+request.Operation+".json"), 256*1024*1024)
	if e != nil {
		return result, e
	}
	if e = nativeExportDecode(raw, &result); e != nil {
		return result, e
	}
	if result.ExecutableSHA256 != request.ExecutableSHA256 || result.AssetManifestSHA256 != request.AssetManifestSHA256 || result.Version != 1 || !result.OK || result.Operation != request.Operation || result.Nonce != request.Nonce || result.StoreUUID != request.StoreUUID || result.BundleIdentifier != request.BundleIdentifier || result.ProcessName != "otto-desktop" || !result.EphemeralBootstrapVerified || result.SourceProfileBooted || result.DefaultStoreAccessed {
		return result, errors.New("native export actual result not bound to selected context")
	}
	library, e := filepath.EvalSymlinks(result.LibraryDirectory)
	if e != nil || library != filepath.Join(request.Root, "home", "Library") {
		return result, errors.New("native export library escaped private HOME")
	}
	if request.Operation == "cleanup" {
		if !result.SelectedUUIDAbsent || result.SnapshotJSON != "" {
			return result, errors.New("native export public cleanup unproved")
		}
	} else {
		if !result.ActualViewStoreVerified || result.SnapshotJSON == "" {
			return result, errors.New("native export original view/codec unproved")
		}
		if request.Operation == "prepare" && result.SnapshotJSON != `{"version":1,"editor":null,"clip":null}` {
			return result, errors.New("native export fresh store not empty")
		}
	}
	return result, nil
}
