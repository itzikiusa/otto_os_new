package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

const (
	maxBinaryBytes = 128 * 1024 * 1024
	maxActiveBytes = 4096
)

func assetNames(slug string) (binary, archive string) {
	stem := "otto-plugin-" + slug + "-" + runtime.GOOS + "-" + runtime.GOARCH
	binary = stem
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	return binary, stem + ".tar.gz"
}

type installOptions struct {
	channel  string
	tag      string
	prebuilt bool
	ifAbsent bool
	hostUI   *hostUIABI
}

func installPlugin(ctx context.Context, root, slug string, opts installOptions) (releaseDownload, error) {
	repo := "itzikiusa/otto-plugin-" + slug
	binary, archive := assetNames(slug)
	releaseBinary := binary
	if !opts.prebuilt {
		archive = uiAssetName(slug)
		releaseBinary = archive
	}
	release, err := findTaggedRelease(ctx, repo, opts.channel, opts.tag, releaseBinary, archive)
	if err != nil {
		return releaseDownload{}, err
	}
	err = activate(ctx, root, slug, repo, binary, release, opts)
	return release, err
}

func activate(ctx context.Context, root, slug, repo, binary string, release releaseDownload, opts installOptions) error {
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	if err := requireDirectory(root); err != nil {
		return err
	}
	pluginDir := filepath.Join(root, slug)
	versionsDir := filepath.Join(pluginDir, "versions")
	for _, dir := range []string{pluginDir, versionsDir} {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := requireDirectory(dir); err != nil {
			return err
		}
	}
	active := filepath.Join(pluginDir, "active.json")
	if uiOnlySlug(slug) && !opts.prebuilt {
		return activateUIOnly(ctx, active, versionsDir, slug, repo, binary, release, opts)
	}
	if err := verifyActive(active, versionsDir, slug, binary); err != nil {
		return fmt.Errorf("invalid active.json: %w", err)
	}
	var selected selection
	var err error
	if opts.prebuilt {
		selected, err = stageVersion(ctx, versionsDir, repo, slug, binary, release)
	} else {
		selected, err = stageBuiltVersion(ctx, versionsDir, repo, slug, binary, release)
	}
	if err != nil {
		return err
	}
	candidate := filepath.Join(versionsDir, selected.Version)
	if err := opts.hostUI.check(candidate, slug, selected.Package); err != nil {
		return err
	}
	if slug == "threads" {
		if err := verifyThreadsExports(candidate, selected); err != nil {
			return err
		}
	}
	if slug == "workflows" || slug == "personal-agents" {
		if err := ensureThreads(ctx, root, opts); err != nil {
			return fmt.Errorf("%s requires Threads: %w", slug, err)
		}
	}
	if opts.prebuilt && slug == "connectors" && selected.Package != nil {
		executable := filepath.Join(versionsDir, selected.Version, selected.Asset)
		prepareWorker(ctx, versionsDir, executable)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.ifAbsent {
		err := writeSelectionFile(active, selected, os.Link)
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		// An explicit selection arrived while this package was being staged.
		return nil
	}
	return writeSelection(active, selected)
}

func requireDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s must be a real directory", path)
	}
	return nil
}

func verifyActive(active, versionsDir, slug, asset string) error {
	data, err := readRegular(active, maxActiveBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var previous selection
	if err := json.Unmarshal(data, &previous); err != nil {
		return err
	}
	return verifySelection(versionsDir, slug, asset, previous)
}

func verifySelection(versionsDir, slug, asset string, previous selection) error {
	if previous.Kind != "" || !validSelectedVersion(previous) || previous.Asset != asset || !sha256Pattern.MatchString(previous.SHA256) {
		return errors.New("selection has invalid version, platform asset, or SHA-256")
	}
	dir := filepath.Join(versionsDir, previous.Version)
	if previous.Package != nil {
		if err := requireDirectory(dir); err != nil {
			return err
		}
		receipt, err := readPackageReceipt(dir)
		if err != nil {
			return err
		}
		if receipt.Version != previous.Version || receipt.Asset != previous.Asset || receipt.SHA256 != previous.SHA256 || *receipt.Package != *previous.Package || !sameSource(receipt.Source, previous.Source) {
			return errors.New("package receipt disagrees with the active selection")
		}
	}
	return verifyVersion(dir, slug, previous)
}

func stageVersion(ctx context.Context, versionsDir, repo, slug, binary string, release releaseDownload) (selection, error) {
	dest := filepath.Join(versionsDir, release.Version)
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return cachedVersion(dest, slug, binary, release)
	}
	stage, err := os.MkdirTemp(versionsDir, ".stage-")
	if err != nil {
		return selection{}, err
	}
	defer os.RemoveAll(stage)

	selected := selection{Version: release.Version, Asset: binary, SHA256: release.SHA256}
	payload := filepath.Join(stage, binary)
	if release.Asset != binary {
		var err error
		selected, err = downloadPackage(ctx, stage, repo, slug, binary, release)
		if err != nil {
			return selection{}, err
		}
	} else if err := download(ctx, payload, repo, release, maxBinaryBytes); err != nil {
		return selection{}, err
	}
	if err := os.Chmod(payload, 0500); err != nil {
		return selection{}, err
	}
	// The destination contains a file when a concurrent install wins the rename.
	// Keep that immutable directory and accept it only after verifying its binary.
	if err := os.Rename(stage, dest); err != nil {
		if cached, cacheErr := cachedVersion(dest, slug, binary, release); cacheErr == nil {
			return cached, nil
		}
		return selection{}, fmt.Errorf("publish %s: %w", dest, err)
	}
	return selected, nil
}

func cachedVersion(dir, slug, binary string, release releaseDownload) (selection, error) {
	if err := requireDirectory(dir); err != nil {
		return selection{}, err
	}
	selected := selection{Version: release.Version, Asset: binary, SHA256: release.SHA256}
	if release.Asset == binary {
		if _, err := os.Lstat(filepath.Join(dir, packageReceipt)); !errors.Is(err, os.ErrNotExist) {
			return selection{}, fmt.Errorf("%s already includes a package. Select a different release version", dir)
		}
	} else {
		receipt, err := readPackageReceipt(dir)
		if err != nil {
			return selection{}, fmt.Errorf("%s already exists and its package receipt could not be read: %w", dir, err)
		}
		if receipt.Version != release.Version || receipt.Asset != binary || receipt.Package.ArchiveSHA256 != release.SHA256 {
			return selection{}, fmt.Errorf("%s already exists and does not match the published package digest", dir)
		}
		selected = receipt
	}
	return selected, verifyVersion(dir, slug, selected)
}

func readPackageReceipt(dir string) (selection, error) {
	data, err := readRegular(filepath.Join(dir, packageReceipt), maxActiveBytes)
	if err != nil {
		return selection{}, err
	}
	var receipt selection
	if err := json.Unmarshal(data, &receipt); err != nil {
		return selection{}, fmt.Errorf("invalid package receipt: %w", err)
	}
	if receipt.Kind != "" || receipt.Package == nil {
		return selection{}, errors.New("missing worker package data in receipt")
	}
	return receipt, nil
}

func verifyVersion(dir, slug string, release selection) error {
	if err := requireDirectory(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, release.Asset)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0100 == 0 {
		return fmt.Errorf("%s must be a regular executable file", path)
	}
	if release.Package != nil {
		verified, err := verifySourcePackage(dir, slug, release.Version, release.Asset, release.Package.ArchiveSHA256, release.Source)
		if err != nil {
			return err
		}
		if *verified.Package != *release.Package || verified.SHA256 != release.SHA256 {
			return errors.New("package manifest or executable disagrees with selection SHA-256")
		}
		return nil
	}
	return verifyDigest(path, release.SHA256, maxBinaryBytes)
}

func openRegular(path string, maxSize int64) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxSize {
		return nil, fmt.Errorf("%s must be a nonempty regular file of at most %d bytes", path, maxSize)
	}
	return os.Open(path)
}

func readRegular(path string, maxSize int64) ([]byte, error) {
	file, err := openRegular(path, maxSize)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if int64(len(data)) > maxSize {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, maxSize)
	}
	return data, err
}

func verifyDigest(path, want string, maxSize int64) error {
	file, err := openRegular(path, maxSize)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	read, err := io.Copy(hash, io.LimitReader(file, maxSize+1))
	if err != nil {
		return err
	}
	if read > maxSize {
		return fmt.Errorf("%s exceeds %d bytes", path, maxSize)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return fmt.Errorf("SHA-256 mismatch for %s (expected %s, got %s)", path, want, got)
	}
	return nil
}

func writeSelection(path string, release selection) error {
	return writeSelectionFile(path, release, os.Rename)
}

func writeSelectionFile[T any](path string, release T, publish func(string, string) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".selection-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encodeErr := json.NewEncoder(file).Encode(release)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(encodeErr, syncErr, closeErr); err != nil {
		return err
	}
	return publish(file.Name(), path)
}

type boundedDownload struct {
	io.Writer
	remaining int64
}

func (w *boundedDownload) Write(b []byte) (int, error) {
	if int64(len(b)) > w.remaining {
		return 0, errors.New("GitHub response exceeds download size limit")
	}
	n, err := w.Writer.Write(b)
	w.remaining -= int64(n)
	return n, err
}

func download(ctx context.Context, path, repo string, release releaseDownload, maxSize int64) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	command := ghCommand(ctx, "release", "download", release.Version, "--repo", "github.com/"+repo,
		"--pattern", release.Asset, "--output", "-")
	command.Stdout = &boundedDownload{Writer: file, remaining: maxSize}
	runErr := command.Run()
	closeErr := file.Close()
	if err := errors.Join(runErr, closeErr); err != nil {
		return fmt.Errorf("download %s: %w", release.Asset, err)
	}
	return verifyDigest(path, release.SHA256, maxSize)
}
