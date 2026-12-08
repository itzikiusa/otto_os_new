package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"otto/internal/adoption"
	"otto/internal/secrets"
	"otto/internal/spa"
	"path/filepath"
	"strings"
	"time"
)

// This explicit local descriptor names ALREADY COPIED inactive inputs. No
// default/real profile discovery, program selection or activation toggle exists.
type nativePreparationRequest struct {
	Version          int                      `json:"version"`
	Input            adoption.Inputs          `json:"input"`
	UIAssetDirectory string                   `json:"ui_asset_directory"`
	Capture          nativePreparationCapture `json:"capture"`
}
type nativePreparationCapture struct {
	Workspace       string                   `json:"workspace"`
	Origins         string                   `json:"origins"`
	TopDirectory    string                   `json:"top_directory"`
	ClientDirectory string                   `json:"client_directory"`
	Stores          []nativePreparationStore `json:"stores"`
}
type nativePreparationStore struct {
	Store            string `json:"store"`
	DatabaseRelative string `json:"database_relative"`
}
type nativePreparationReceipt struct {
	Version                   int      `json:"version"`
	PreparedOnly              bool     `json:"prepared_only"`
	SchedulersStarted         bool     `json:"schedulers_started"`
	RequiresExplicitSelection bool     `json:"requires_explicit_selection"`
	PreparedDirectory         string   `json:"prepared_directory"`
	ProfileDirectory          string   `json:"profile_directory"`
	ReceiptSHA256             string   `json:"receipt_sha256"`
	Generation                string   `json:"generation"`
	ContinuityVersion         int      `json:"continuity_version"`
	IndexedDBSHA256           string   `json:"indexed_db_sha256"`
	NativeProofDirectory      string   `json:"native_proof_directory"`
	ActivationArguments       []string `json:"activation_arguments"`
}

func parseNativePreparationSelector(args []string) (bool, string, error) {
	selected := false
	for _, arg := range args {
		if arg == "--prepare-native-continuity" || strings.HasPrefix(arg, "--prepare-native-continuity=") {
			selected = true
		}
	}
	if !selected {
		return false, "", nil
	}
	var path string
	if len(args) == 2 && args[0] == "--prepare-native-continuity" {
		path = args[1]
	} else if len(args) == 1 && strings.HasPrefix(args[0], "--prepare-native-continuity=") {
		path = strings.TrimPrefix(args[0], "--prepare-native-continuity=")
	} else {
		return true, "", errors.New("native preparation selector must be exclusive with one copied-input request")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return true, "", errors.New("native preparation selector requires an absolute canonical request")
	}
	return true, path, nil
}
func loadNativePreparationRequest(ctx context.Context, path string) (nativePreparationRequest, error) {
	var request nativePreparationRequest
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return request, errors.New("explicit absolute copied-input request required")
	}
	physical, e := filepath.EvalSymlinks(path)
	if e != nil || physical != path {
		return request, errors.New("canonical copied-input request required")
	}
	if _, e = nativeExportPrivateInfo(filepath.Dir(path), true); e != nil {
		return request, e
	}
	raw, e := nativeExportReadPrivate(ctx, path, 65536)
	if e != nil {
		return request, e
	}
	if e = nativeExportDecode(raw, &request); e != nil {
		return request, e
	}
	if request.Version != 1 || request.Input.OwnerUID != uint32(os.Getuid()) || !nativeExportSHA.MatchString(request.Input.Generation) {
		return request, errors.New("copied-input generation/owner required")
	}
	for _, directory := range []string{request.Input.SourceProfile, request.Input.NativeDirectory} {
		if e = nativeExportOwnedDirectory(directory); e != nil {
			return request, e
		}
		marker, e := nativeExportReadPrivate(ctx, filepath.Join(directory, secrets.ValidationMarker), 65536)
		if e != nil || len(marker) == 0 {
			return request, errors.New("preparation requires explicit inactive copied profiles")
		}
	}
	if !filepath.IsAbs(request.Input.Destination) || filepath.Clean(request.Input.Destination) != request.Input.Destination {
		return request, errors.New("explicit new copied destination required")
	}
	if _, e = os.Lstat(request.Input.Destination); !os.IsNotExist(e) {
		return request, errors.New("preparation never rewrites existing selected generations")
	}
	if !filepath.IsAbs(request.UIAssetDirectory) {
		return request, errors.New("explicit built UI directory required")
	}
	physical, e = filepath.EvalSymlinks(request.UIAssetDirectory)
	if e != nil || physical != request.UIAssetDirectory {
		return request, errors.New("canonical built UI directory required")
	}
	return request, nil
}
func runNativePreparation(ctx context.Context, path string, stdout, stderr io.Writer) int {
	request, e := loadNativePreparationRequest(ctx, path)
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native preparation request:", e)
		return 1
	}
	assets, e := spa.NewDirectory(request.UIAssetDirectory)
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native preparation built UI:", e)
		return 1
	}
	defer assets.Close()
	if index, ok := assets.Load("index.html"); !ok || len(index) == 0 {
		fmt.Fprintln(stderr, "otto-desktop: native preparation built UI index missing")
		return 1
	}
	exportDirectory := filepath.Join(request.UIAssetDirectory, "continuity-export")
	manifest, e := nativeExportReadSource(ctx, filepath.Join(exportDirectory, "manifest.json"), 65536)
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native preparation export asset manifest unavailable")
		return 1
	}
	options := nativeExportCaptureOptions{Workspace: request.Capture.Workspace, AssetsDirectory: exportDirectory, AssetManifestSHA256: nativeExportDigest(manifest), Origins: request.Capture.Origins, TopDirectory: request.Capture.TopDirectory, ClientDirectory: request.Capture.ClientDirectory}
	for _, selection := range request.Capture.Stores {
		options.Stores = append(options.Stores, nativeExportStoreSelection{Store: selection.Store, DatabaseRelative: selection.DatabaseRelative})
	}
	prepared, owner, prepareErr := prepareNativeContinuity(ctx, request.Input, options)
	if owner != nil {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
		cleanupErr := owner.Close(cleanupCtx)
		cancel()
		if cleanupErr != nil {
			// Returning while an original process remains unproved would discard its
			// only concrete custodian. Keep it until original executors joined. A
			// failed public-UUID cleanup remains a hard error with private evidence.
			fmt.Fprintln(stderr, "otto-desktop: native preparation cleanup held; private evidence:", owner.root)
			for {
				pending := false
				for _, executor := range owner.executors {
					joinCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					joinErr := executor.Close(joinCtx)
					cancel()
					if joinErr != nil {
						pending = true
					}
				}
				if !pending {
					break
				}
				time.Sleep(time.Second)
			}
			fmt.Fprintln(stderr, "otto-desktop: native preparation public-store cleanup failed; no activation")
			return 1
		}
	}
	if prepareErr != nil {
		fmt.Fprintln(stderr, "otto-desktop: native preparation failed:", prepareErr)
		return 1
	}
	selection, e := prepared.ContinuitySelection()
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native preparation selected receipt unavailable")
		return 1
	}
	phase, e := prepared.Journal().Status(ctx, selection.Generation, selection.EnvelopeSHA256, selection.TypedPlanSHA256)
	if e != nil || phase != "pending" {
		fmt.Fprintln(stderr, "otto-desktop: native preparation must remain inactive/pending")
		return 1
	}
	self, e := os.Executable()
	if e != nil {
		fmt.Fprintln(stderr, "otto-desktop: native preparation executable unavailable")
		return 1
	}
	self, e = filepath.EvalSymlinks(self)
	if e != nil {
		return 1
	}
	output := nativePreparationReceipt{Version: 1, PreparedOnly: true, SchedulersStarted: false, RequiresExplicitSelection: true, PreparedDirectory: filepath.Dir(prepared.ProfileDirectory()), ProfileDirectory: prepared.ProfileDirectory(), ReceiptSHA256: prepared.ReceiptSHA256(), Generation: selection.Generation, ContinuityVersion: selection.ContinuityVersion, IndexedDBSHA256: selection.IndexedDBSHA256, NativeProofDirectory: owner.root, ActivationArguments: []string{self, "--data-dir", prepared.ProfileDirectory(), "--ui-dir", request.UIAssetDirectory, "--selected-prepared-dir", filepath.Dir(prepared.ProfileDirectory()), "--selected-prepared-sha", prepared.ReceiptSHA256()}}
	if e = json.NewEncoder(stdout).Encode(output); e != nil {
		return 1
	}
	return 0
}
