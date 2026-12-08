package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
)

type nativeExportAssetFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}
type nativeExportAssetManifest struct {
	Version      int                     `json:"version"`
	Module       string                  `json:"module"`
	Files        []nativeExportAssetFile `json:"files"`
	SourceSHA256 map[string]string       `json:"source_sha256"`
}
type nativeExportAssetWire struct {
	Module string            `json:"module"`
	Files  map[string][]byte `json:"files"`
}

var nativeExportModuleName = regexp.MustCompile(`^assets/native-export-([a-f0-9]{64})\.js$`)

func nativeExportLoadAssets(ctx context.Context, request nativeExportRequest) ([]byte, error) {
	empty := nativeExportAssetWire{Files: map[string][]byte{}}
	if request.Operation == "cleanup" {
		return json.Marshal(empty)
	}
	directory := filepath.Join(request.Root, "assets")
	if _, e := nativeExportPrivateInfo(directory, true); e != nil {
		return nil, e
	}
	if _, e := nativeExportPrivateInfo(filepath.Join(directory, "assets"), true); e != nil {
		return nil, e
	}
	raw, e := nativeExportReadPrivate(ctx, filepath.Join(directory, "manifest.json"), 65536)
	if e != nil {
		return nil, e
	}
	if nativeExportDigest(raw) != request.AssetManifestSHA256 {
		return nil, errors.New("native export selected manifest changed")
	}
	manifest, e := nativeExportParseAssetManifest(raw)
	if e != nil {
		return nil, e
	}
	wire := nativeExportAssetWire{Module: manifest.Module, Files: map[string][]byte{}}
	for _, asset := range manifest.Files {
		payload, e := nativeExportReadPrivate(ctx, filepath.Join(directory, asset.Path), asset.Bytes)
		if e != nil {
			return nil, e
		}
		if int64(len(payload)) != asset.Bytes || nativeExportDigest(payload) != asset.SHA256 {
			return nil, errors.New("native export asset bytes changed")
		}
		wire.Files[asset.Path] = payload
	}
	return json.Marshal(wire)
}

func nativeExportParseAssetManifest(raw []byte) (nativeExportAssetManifest, error) {
	var manifest nativeExportAssetManifest
	if e := nativeExportDecode(raw, &manifest); e != nil {
		return manifest, e
	}
	moduleName := nativeExportModuleName.FindStringSubmatch(manifest.Module)
	if manifest.Version != 1 || len(moduleName) != 2 || len(manifest.Files) != 2 || len(manifest.SourceSHA256) != 2 {
		return manifest, errors.New("native export closed asset manifest required")
	}
	for _, key := range []string{"ui/src/lib/continuity/nativeExportEntry.ts", "ui/src/lib/continuity/indexedDB.ts"} {
		if !nativeExportSHA.MatchString(manifest.SourceSHA256[key]) {
			return manifest, errors.New("native export source provenance missing")
		}
	}
	for index, asset := range manifest.Files {
		expected := manifest.Module
		if index == 1 {
			expected = "index.html"
		}
		if asset.Path != expected || !nativeExportSHA.MatchString(asset.SHA256) || asset.Bytes <= 0 || asset.Bytes > 2*1024*1024 {
			return manifest, errors.New("native export asset surface unqualified")
		}
		if index == 0 && asset.SHA256 != moduleName[1] {
			return manifest, errors.New("native export module name/digest mismatch")
		}
	}
	return manifest, nil
}
