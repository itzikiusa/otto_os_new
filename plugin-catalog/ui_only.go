package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
)

const uiOnlyKind = "ui_only"

func uiOnlySlug(slug string) bool {
	return slug == "home"
}

type uiOnlySelection struct {
	Kind    string           `json:"kind"`
	Version string           `json:"version"`
	Package packageSelection `json:"package"`
	Source  uiOnlySource     `json:"source"`
}

type uiOnlySource struct {
	Tag      string `json:"tag"`
	Commit   string `json:"commit"`
	UISHA256 string `json:"ui_archive_sha256"`
}

type uiOnlyDescriptor struct {
	Schema  int             `json:"schema"`
	Kind    string          `json:"kind"`
	Plugin  string          `json:"plugin"`
	Version string          `json:"version"`
	HostABI int             `json:"host_abi"`
	UI      uiManifestEntry `json:"ui"`
}

type uiManifestEntry struct {
	Manifest string `json:"manifest"`
	SHA256   string `json:"sha256"`
}

func activateUIOnly(ctx context.Context, active, versions, slug, repo, legacyBinary string, release releaseDownload, opts installOptions) error {
	if err := verifyPreviousUIOnly(active, versions, slug, legacyBinary); err != nil {
		return fmt.Errorf("invalid active.json: %w", err)
	}
	ref, err := resolveReleaseSource(ctx, repo, release.Version)
	if err != nil {
		return err
	}
	selected, err := stageUIOnly(ctx, versions, slug, ref, release)
	if err != nil {
		return err
	}
	if err := opts.hostUI.check(filepath.Join(versions, selected.Version), slug, &selected.Package); err != nil {
		return err
	}
	if err := ref.checkTag(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if opts.ifAbsent {
		err := writeSelectionFile(active, selected, os.Link)
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	return writeSelectionFile(active, selected, os.Rename)
}

func verifyPreviousUIOnly(active, versions, slug, legacyBinary string) error {
	data, err := readRegular(active, maxActiveBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var header struct{ Kind string }
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Kind != uiOnlyKind {
		return verifyActive(active, versions, slug, legacyBinary)
	}
	selected, err := decodeUIOnlyJSON[uiOnlySelection](data)
	if err != nil || !validUIOnlySelection(selected) {
		return errors.New("invalid UI-only selection")
	}
	dir := filepath.Join(versions, selected.Version)
	return verifyInstalledUIOnly(dir, slug, selected)
}

func stageUIOnly(ctx context.Context, versions, slug string, ref sourceReference, release releaseDownload) (uiOnlySelection, error) {
	version := localBuildVersion(ref.tag, ref.commit)
	source := uiOnlySource{Tag: ref.tag, Commit: ref.commit, UISHA256: release.SHA256}
	if len(version) > 128 {
		return uiOnlySelection{}, errors.New("release tag is too long for a UI-only selection")
	}

	dest := filepath.Join(versions, version)
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return cachedUIOnly(dest, slug, version, source)
	}
	scratch, err := os.MkdirTemp(versions, ".ui-release-")
	if err != nil {
		return uiOnlySelection{}, err
	}
	defer os.RemoveAll(scratch)
	ui, err := fetchReleaseUI(ctx, scratch, ref.repo, release)
	if err != nil {
		return uiOnlySelection{}, err
	}
	stage := filepath.Dir(ui)
	data, err := readRegular(filepath.Join(stage, uiManifest), maxManifestBytes)
	if err != nil {
		return uiOnlySelection{}, err
	}
	manifestSHA := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := verifyStagedUI(stage, slug, manifestSHA, ""); err != nil {
		return uiOnlySelection{}, err
	}
	if err := verifyUIOnlyEntries(data, slug); err != nil {
		return uiOnlySelection{}, err
	}
	descriptor, err := json.Marshal(uiOnlyDescriptor{
		Schema: 2, Kind: uiOnlyKind, Plugin: slug, Version: version, HostABI: 1,
		UI: uiManifestEntry{Manifest: uiManifest, SHA256: manifestSHA},
	})
	if err != nil {
		return uiOnlySelection{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, packageManifest), descriptor, 0600); err != nil {
		return uiOnlySelection{}, err
	}
	selected := uiOnlySelection{
		Kind: uiOnlyKind, Version: version, Source: source,
		Package: packageSelection{
			Manifest: packageManifest, SHA256: fmt.Sprintf("%x", sha256.Sum256(descriptor)), ArchiveSHA256: release.SHA256,
		},
	}
	if err := writeSelectionFile(filepath.Join(stage, packageReceipt), selected, os.Rename); err != nil {
		return uiOnlySelection{}, err
	}
	if err := ctx.Err(); err != nil {
		return uiOnlySelection{}, err
	}
	if err := os.Rename(stage, dest); err != nil {
		if cached, cacheErr := cachedUIOnly(dest, slug, version, source); cacheErr == nil {
			return cached, nil
		}
		return uiOnlySelection{}, fmt.Errorf("publish UI-only version: %w", err)
	}
	return selected, nil
}

func validUIOnlySelection(selected uiOnlySelection) bool {
	source := selected.Source
	return selected.Kind == uiOnlyKind && len(selected.Version) <= 128 &&
		versionPattern.MatchString(source.Tag) && gitCommitPattern.MatchString(source.Commit) &&
		selected.Version == localBuildVersion(source.Tag, source.Commit) &&
		sha256Pattern.MatchString(source.UISHA256) && selected.Package.ArchiveSHA256 == source.UISHA256 &&
		selected.Package.Manifest == packageManifest && sha256Pattern.MatchString(selected.Package.SHA256)
}

func cachedUIOnly(dir, slug, version string, source uiOnlySource) (uiOnlySelection, error) {
	receipt, err := readUIOnlyReceipt(dir)
	if err != nil {
		return uiOnlySelection{}, err
	}
	if receipt.Version != version || receipt.Source != source || !validUIOnlySelection(receipt) {
		return uiOnlySelection{}, errors.New("cached UI-only version disagrees with the selected release source or archive")
	}
	return receipt, verifyUIOnlyTree(dir, slug, receipt)
}

func verifyInstalledUIOnly(dir, slug string, selected uiOnlySelection) error {
	receipt, err := readUIOnlyReceipt(dir)
	if err != nil {
		return err
	}
	if receipt != selected {
		return errors.New("UI-only receipt disagrees with the active selection")
	}
	return verifyUIOnlyTree(dir, slug, receipt)
}

func readUIOnlyReceipt(dir string) (uiOnlySelection, error) {
	if err := requireDirectory(dir); err != nil {
		return uiOnlySelection{}, err
	}
	body, err := readRegular(filepath.Join(dir, packageReceipt), maxActiveBytes)
	if err != nil {
		return uiOnlySelection{}, err
	}
	return decodeUIOnlyJSON[uiOnlySelection](body)
}

func verifyUIOnlyTree(dir, slug string, selected uiOnlySelection) error {
	data, err := readRegular(filepath.Join(dir, packageManifest), maxDescriptorSize)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != selected.Package.SHA256 {
		return errors.New("UI-only descriptor digest disagrees with its selection")
	}
	descriptor, err := decodeUIOnlyJSON[uiOnlyDescriptor](data)
	if err != nil || !uiOnlySlug(slug) || descriptor.Schema != 2 || descriptor.Kind != uiOnlyKind ||
		descriptor.Plugin != slug || descriptor.Version != selected.Version || descriptor.HostABI != 1 ||
		descriptor.UI.Manifest != uiManifest || !sha256Pattern.MatchString(descriptor.UI.SHA256) {
		return errors.New("incompatible UI-only descriptor")
	}
	files, err := scanPackageLayout(dir, "", true)
	if err != nil {
		return err
	}
	if err := verifyUI(dir, slug, descriptor.UI.SHA256, files); err != nil {
		return err
	}
	manifest, err := readRegular(filepath.Join(dir, uiManifest), maxManifestBytes)
	if err != nil {
		return err
	}
	return verifyUIOnlyEntries(manifest, slug)
}

func verifyUIOnlyEntries(data []byte, slug string) error {
	var manifest struct {
		uiDescriptor
		Tools *[]string `json:"tools"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if slug != "home" || len(manifest.Routes) != 1 || manifest.Routes[slug].Export != "default" ||
		manifest.Embeds["homeNeedsYouLink"].Export != "default" {
		return errors.New("Home UI must export the canonical page and Needs you link")
	}
	if manifest.Tools != nil && !slices.Equal(*manifest.Tools, packageMCPTools(slug)) {
		return errors.New("Home UI can declare only the canonical list_workspaces tool")
	}
	return nil
}

func decodeUIOnlyJSON[T any](data []byte) (T, error) {
	var value T
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return value, errors.New("unexpected data after UI-only JSON")
	}
	return value, nil
}
