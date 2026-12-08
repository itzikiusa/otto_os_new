package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	packageManifest   = "otto-plugin.json"
	uiManifest        = "ui/manifest.json"
	packageReceipt    = ".otto-release.json"
	maxPackageBytes   = 192 * 1024 * 1024
	maxExpandedBytes  = 256 * 1024 * 1024
	maxPackageEntries = 4096
	maxManifestBytes  = 2 * 1024 * 1024
	maxDescriptorSize = 32 * 1024
	maxUIAssetBytes   = 64 * 1024 * 1024
)

var (
	pathComponent = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)
	toolID        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

type packageDescriptor struct {
	Schema         int    `json:"schema"`
	Plugin         string `json:"plugin"`
	Version        string `json:"version"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	HostABI        int    `json:"host_abi"`
	WorkerProtocol int    `json:"worker_protocol"`
	Executable     struct {
		File   string `json:"file"`
		SHA256 string `json:"sha256"`
	} `json:"executable"`
	UI struct {
		Manifest string `json:"manifest"`
		SHA256   string `json:"sha256"`
	} `json:"ui"`
	Tools          []string       `json:"tools"`
	ConnectorModes connectorModes `json:"connector_modes,omitempty"`
}

type uiEntry struct {
	File   string `json:"file"`
	Export string `json:"export"`
	Source string `json:"source,omitempty"`
}

type uiDescriptor struct {
	Schema int                `json:"schema"`
	Plugin string             `json:"plugin"`
	Routes map[string]uiEntry `json:"routes"`
	Embeds map[string]uiEntry `json:"embeds"`
	Styles []string           `json:"styles"`
	Assets map[string]string  `json:"assets"`
}

func downloadPackage(ctx context.Context, dir, repo, slug, binary string, release releaseDownload) (selection, error) {
	archive := filepath.Join(dir, ".download.tar.gz")
	if err := download(ctx, archive, repo, release, maxPackageBytes); err != nil {
		return selection{}, err
	}
	if err := unpackPackage(dir, archive, binary); err != nil {
		return selection{}, fmt.Errorf("extract %s: %w", release.Asset, err)
	}
	if err := os.Remove(archive); err != nil {
		return selection{}, err
	}
	verified, err := verifyPackage(dir, slug, release.Version, binary, release.SHA256)
	if err != nil {
		return selection{}, err
	}
	if err := writeSelection(filepath.Join(dir, packageReceipt), verified); err != nil {
		return selection{}, err
	}
	return verified, nil
}

func unpackPackage(dir, archive, binary string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	compressed := bufio.NewReader(file)
	gzipReader, err := gzip.NewReader(compressed)
	if err != nil {
		return err
	}
	defer gzipReader.Close()
	gzipReader.Multistream(false)
	plain := &io.LimitedReader{R: gzipReader, N: maxExpandedBytes + 1}
	archiveReader := tar.NewReader(plain)
	entries := make(map[string]bool)
	for {
		header, err := archiveReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if len(entries) == maxPackageEntries {
			return errors.New("package has too many entries")
		}
		name := strings.TrimSuffix(header.Name, "/")
		isDir := header.Typeflag == tar.TypeDir
		if !isDir && header.Typeflag != tar.TypeReg {
			return fmt.Errorf("invalid archive entry type for %q", name)
		}
		if (!isDir && name != header.Name) || !allowedPackagePath(name, binary, isDir) {
			return fmt.Errorf("invalid archive path %q", name)
		}
		if entries[name] {
			return fmt.Errorf("duplicate archive entry %q", name)
		}
		entries[name] = true
		target := filepath.Join(dir, filepath.FromSlash(name))
		if isDir {
			if err := os.MkdirAll(target, 0700); err != nil {
				return err
			}
			continue
		}
		if header.Size <= 0 || header.Size > entrySize(name, binary) || header.Size >= plain.N {
			return fmt.Errorf("archive entry %q exceeds size limits or is empty", name)
		}
		if err := unpackFile(target, archiveReader, header.Size); err != nil {
			return err
		}
	}
	// Read through the gzip checksum and permit only standard zero tar padding.
	// A second member, junk after the gzip stream, or excessive padding fails.
	var buffer [4096]byte
	for {
		n, err := plain.Read(buffer[:])
		for _, b := range buffer[:n] {
			if b != 0 {
				return errors.New("unexpected data after tar entries")
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if plain.N == 0 {
		return errors.New("unpacked package exceeds size limit")
	}
	if _, err := compressed.Peek(1); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after gzip stream")
	}
	return nil
}

func unpackFile(path string, source io.Reader, size int64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(file, source, size)
	return errors.Join(copyErr, file.Close())
}

func allowedPackagePath(name, binary string, isDir bool) bool {
	if !safePath(name) {
		return false
	}
	if isDir {
		return name == "ui" || strings.HasPrefix(name, "ui/")
	}
	return strings.HasPrefix(name, "ui/") || (binary != "" && (name == packageManifest || name == binary))
}

func safePath(name string) bool {
	if len(name) == 0 || len(name) > 240 || strings.Count(name, "/") > 16 || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if !pathComponent.MatchString(part) || strings.HasSuffix(part, ".") {
			return false
		}
	}
	return true
}

func entrySize(name, binary string) int64 {
	switch name {
	case packageManifest:
		return maxDescriptorSize
	case uiManifest:
		return maxManifestBytes
	case binary:
		return maxBinaryBytes
	default:
		return maxUIAssetBytes
	}
}

func verifyPackage(dir, slug, version, binary, archiveSHA string) (selection, error) {
	return verifySourcePackage(dir, slug, version, binary, archiveSHA, nil)
}

func verifySourcePackage(dir, slug, version, binary, archiveSHA string, source *sourceBuild) (selection, error) {
	files, err := scanPackage(dir, binary)
	if err != nil {
		return selection{}, err
	}
	data, err := readRegular(filepath.Join(dir, packageManifest), maxDescriptorSize)
	if err != nil {
		return selection{}, err
	}
	var descriptor packageDescriptor
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&descriptor); err != nil {
		return selection{}, fmt.Errorf("invalid package manifest: %w", err)
	}
	if decoder.Decode(new(json.RawMessage)) != io.EOF {
		return selection{}, errors.New("invalid trailing data in package manifest")
	}
	if err := verifyDescriptor(descriptor, slug, version, binary); err != nil {
		return selection{}, err
	}
	if source != nil && source.PackageIdentitySHA256 != "" && sourcePackageIdentity(source, descriptor) != source.PackageIdentitySHA256 {
		return selection{}, errors.New("source package identity does not match its descriptor policy")
	}
	if !sha256Pattern.MatchString(archiveSHA) {
		return selection{}, errors.New("invalid archive SHA-256")
	}
	if err := verifyDigest(filepath.Join(dir, binary), descriptor.Executable.SHA256, maxBinaryBytes); err != nil {
		return selection{}, err
	}
	if err := verifyUI(dir, slug, descriptor.UI.SHA256, files); err != nil {
		return selection{}, err
	}
	return selection{
		Version: version,
		Asset:   binary,
		SHA256:  descriptor.Executable.SHA256,
		Package: &packageSelection{
			Manifest:      packageManifest,
			SHA256:        fmt.Sprintf("%x", sha256.Sum256(data)),
			ArchiveSHA256: archiveSHA,
		},
	}, nil
}

func scanPackage(dir, binary string) (map[string]bool, error) {
	return scanPackageLayout(dir, binary, false)
}

func scanPackageLayout(dir, binary string, uiOnly bool) (map[string]bool, error) {
	files := make(map[string]bool)
	entries := 0
	var size int64
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		entries++
		if entries > maxPackageEntries {
			return errors.New("installed package has too many entries")
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		metadata := name == packageReceipt || (uiOnly && name == packageManifest)
		if !allowedPackagePath(name, binary, entry.IsDir()) && !(metadata && entry.Type().IsRegular()) {
			return fmt.Errorf("unexpected package path %q", name)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > entrySize(name, binary) {
			return fmt.Errorf("invalid package file %q", name)
		}
		size += info.Size()
		if size > maxExpandedBytes {
			return errors.New("installed package exceeds size limit")
		}
		if strings.HasPrefix(name, "ui/") && name != uiManifest {
			files[strings.TrimPrefix(name, "ui/")] = true
		}
		return nil
	})
	return files, err
}

func verifyDescriptor(d packageDescriptor, slug, version, binary string) error {
	if d.Schema != 1 || d.HostABI != 1 || d.WorkerProtocol != 1 {
		return fmt.Errorf("incompatible package schema %d, host ABI %d, or worker protocol %d", d.Schema, d.HostABI, d.WorkerProtocol)
	}
	if d.Plugin != slug || d.Version != version || d.OS != runtime.GOOS || d.Arch != runtime.GOARCH {
		return errors.New("package manifest disagrees with release plugin, version, or platform")
	}
	if d.Executable.File != binary || d.UI.Manifest != uiManifest || !sha256Pattern.MatchString(d.Executable.SHA256) || !sha256Pattern.MatchString(d.UI.SHA256) {
		return errors.New("package has an invalid executable or UI manifest path or SHA-256")
	}
	if d.Tools == nil || len(d.Tools) > 256 {
		return errors.New("package must declare a tools array of at most 256 IDs")
	}
	seen := make(map[string]bool)
	for _, id := range d.Tools {
		if !toolID.MatchString(id) || seen[id] {
			return fmt.Errorf("invalid or duplicate tool ID %q", id)
		}
		seen[id] = true
	}
	return validateConnectorModes(slug, d.ConnectorModes)
}

func verifyUI(dir, slug, want string, files map[string]bool) error {
	data, err := readRegular(filepath.Join(dir, filepath.FromSlash(uiManifest)), maxManifestBytes)
	if err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		return errors.New("UI manifest SHA-256 mismatch")
	}
	var descriptor uiDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		return fmt.Errorf("invalid UI manifest: %w", err)
	}
	if descriptor.Schema != 1 || descriptor.Plugin != slug || len(descriptor.Assets) == 0 || len(descriptor.Assets) > maxPackageEntries {
		return errors.New("invalid UI manifest schema, plugin, or asset count")
	}
	for file, digest := range descriptor.Assets {
		if !safePath(file) || !sha256Pattern.MatchString(digest) {
			return fmt.Errorf("invalid UI asset path or SHA-256 for %q", file)
		}
		if !supportedUIAsset(file) {
			return fmt.Errorf("unsupported UI asset type for %q", file)
		}
		if !files[file] {
			return fmt.Errorf("missing UI asset %q", file)
		}
		if err := verifyDigest(filepath.Join(dir, "ui", filepath.FromSlash(file)), digest, maxUIAssetBytes); err != nil {
			return err
		}
	}
	for file := range files {
		if _, exists := descriptor.Assets[file]; !exists {
			return fmt.Errorf("unlisted UI asset %q", file)
		}
	}
	for _, entries := range []map[string]uiEntry{descriptor.Routes, descriptor.Embeds} {
		for name, entry := range entries {
			if entry.Export == "" || !files[entry.File] || filepath.Ext(entry.File) != ".mjs" {
				return fmt.Errorf("invalid UI module %q", name)
			}
		}
	}
	for _, style := range descriptor.Styles {
		if !files[style] || filepath.Ext(style) != ".css" {
			return fmt.Errorf("invalid UI style %q", style)
		}
	}
	return nil
}

// Keep the suffixes in sync with the daemon's first_party_ui::asset_mime.
func supportedUIAsset(path string) bool {
	switch filepath.Ext(path) {
	case ".mjs", ".js", ".css", ".json", ".wasm", ".svg", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif",
		".woff", ".woff2", ".ttf", ".otf", ".mp3", ".wav", ".ogg", ".mp4", ".webm":
		return true
	default:
		return false
	}
}
