package main

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"
)

type sourceBuild struct {
	Tag                   string `json:"tag"`
	Commit                string `json:"commit"`
	UISHA256              string `json:"ui_archive_sha256"`
	Go                    string `json:"go_toolchain"`
	Prepared              bool   `json:"prepared,omitempty"`
	PackageIdentitySHA256 string `json:"package_identity_sha256,omitempty"`
}

func localBuildVersion(tag, identity string) string {
	return tag + "+source." + identity[:12]
}

// The commit pins source-owned connector modes. The built executable and UI
// manifest go into the package receipt after the source and release UI load.
func sourcePackageIdentity(build *sourceBuild, descriptor packageDescriptor) string {
	descriptor.Version = ""
	descriptor.Executable.SHA256 = ""
	descriptor.UI.SHA256 = ""
	descriptor.ConnectorModes = nil
	identity, _ := json.Marshal(struct {
		Schema int
		Commit string
		UI     string
		Policy packageDescriptor
	}{1, build.Commit, build.UISHA256, descriptor})
	return fmt.Sprintf("%x", sha256.Sum256(identity))
}

func validSelectedVersion(selected selection) bool {
	if len(selected.Version) > 128 {
		return false
	}
	b := selected.Source
	if b == nil {
		return versionPattern.MatchString(selected.Version)
	}
	if selected.Package == nil || !versionPattern.MatchString(b.Tag) || !gitCommitPattern.MatchString(b.Commit) ||
		!sha256Pattern.MatchString(b.UISHA256) || b.Go == "" {
		return false
	}
	identity := b.PackageIdentitySHA256
	if identity == "" {
		identity = b.Commit
	} else if !sha256Pattern.MatchString(identity) {
		return false
	}
	return selected.Version == localBuildVersion(b.Tag, identity)
}

func sameSource(a, b *sourceBuild) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func stageBuiltVersion(ctx context.Context, versions, repo, slug, binary string, release releaseDownload) (selection, error) {
	ref, err := resolveReleaseSource(ctx, repo, release.Version)
	if err != nil {
		return selection{}, err
	}
	descriptor := descriptorForPack(slug, "", binary)
	expected := sourceBuild{Tag: release.Version, Commit: ref.commit, UISHA256: release.SHA256}
	expected.PackageIdentitySHA256 = sourcePackageIdentity(&expected, descriptor)
	version := localBuildVersion(release.Version, expected.PackageIdentitySHA256)
	if len(version) > 128 {
		return selection{}, errors.New("release tag is too long for a local build selection")
	}
	dest := filepath.Join(versions, version)
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		selected, err := cachedBuild(dest, slug, binary, version, expected, expected.PackageIdentitySHA256)
		if err != nil {
			return selection{}, err
		}
		return selected, ref.checkTag(ctx)
	}
	legacy := expected
	legacy.PackageIdentitySHA256 = ""
	legacyVersion := localBuildVersion(release.Version, ref.commit)
	if selected, err := cachedBuild(filepath.Join(versions, legacyVersion), slug, binary, legacyVersion, legacy, expected.PackageIdentitySHA256); err == nil {
		return selected, ref.checkTag(ctx)
	}
	scratch, err := os.MkdirTemp(versions, ".build-")
	if err != nil {
		return selection{}, err
	}
	defer os.RemoveAll(scratch)
	source, err := fetchResolvedSource(ctx, ref, scratch)
	if err != nil {
		return selection{}, err
	}
	ui, err := fetchReleaseUI(ctx, scratch, repo, release)
	if err != nil {
		return selection{}, err
	}
	worker := filepath.Join(scratch, binary)
	if err := buildReleaseWorker(ctx, source, slug, worker); err != nil {
		return selection{}, err
	}
	built, err := buildinfo.ReadFile(worker)
	if err != nil {
		return selection{}, err
	}
	expected.Go = built.GoVersion
	stage, err := os.MkdirTemp(scratch, "package-")
	if err != nil {
		return selection{}, err
	}
	descriptor.Version = version
	descriptor.ConnectorModes, err = sourceConnectorModes(source.Dir, slug)
	if err != nil {
		return selection{}, err
	}
	files, err := stagePackInputs(ctx, stage, worker, ui, descriptor)
	if err != nil {
		return selection{}, err
	}
	archiveDigest, err := archiveDigest(ctx, stage, files, binary, io.Discard)
	if err != nil {
		return selection{}, err
	}
	selected, err := verifySourcePackage(stage, slug, version, binary, archiveDigest, &expected)
	if err != nil {
		return selection{}, err
	}
	executable := filepath.Join(stage, binary)
	if err := os.Chmod(executable, 0500); err != nil {
		return selection{}, err
	}
	expected.Prepared = prepareWorker(ctx, scratch, executable)
	selected.Source = &expected
	if err := writeSelection(filepath.Join(stage, packageReceipt), selected); err != nil {
		return selection{}, err
	}
	if err := ref.checkTag(ctx); err != nil {
		return selection{}, err
	}
	if err := ctx.Err(); err != nil {
		return selection{}, err
	}
	if err := os.Rename(stage, dest); err != nil {
		if cached, cacheErr := cachedBuild(dest, slug, binary, version, expected, expected.PackageIdentitySHA256); cacheErr == nil {
			return cached, nil
		}
		return selection{}, fmt.Errorf("publish locally built plugin: %w", err)
	}
	return selected, nil
}

func cachedBuild(dir, slug, binary, version string, expected sourceBuild, requiredIdentity string) (selection, error) {
	if err := requireDirectory(dir); err != nil {
		return selection{}, err
	}
	selected, err := readPackageReceipt(dir)
	if err != nil {
		return selection{}, err
	}
	if selected.Source != nil {
		expected.Go = selected.Source.Go
		expected.Prepared = selected.Source.Prepared
	}
	if selected.Version != version || !validSelectedVersion(selected) || selected.Asset != binary ||
		!sameSource(selected.Source, &expected) {
		return selection{}, fmt.Errorf("cached build %s disagrees with the selected release source or UI", version)
	}
	checked := selected
	source := *selected.Source
	source.PackageIdentitySHA256 = requiredIdentity
	checked.Source = &source
	return selected, verifyVersion(dir, slug, checked)
}

// The package is already verified. Starting the exact staged executable once
// lets the OS prepare its image before the active version changes. The worker
// receives an empty stream and no profile or application data.
func prepareWorker(ctx context.Context, scratch, executable string) bool {
	home, err := os.MkdirTemp(scratch, "runtime-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(home)
	warm, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	command := exec.CommandContext(warm, executable)
	command.Dir = home
	command.Env = []string{"HOME=" + home, "TMPDIR=" + home}
	if runtime.GOOS == "windows" {
		command.Env = append(command.Env, "USERPROFILE="+home, "TEMP="+home)
		for _, key := range []string{"SystemRoot", "WINDIR"} {
			if value, ok := os.LookupEnv(key); ok {
				command.Env = append(command.Env, key+"="+value)
			}
		}
	}
	return command.Run() == nil
}

func sourceConnectorModes(dir, slug string) (connectorModes, error) {
	if slug != "connectors" {
		return nil, nil
	}
	data, err := readRegular(filepath.Join(dir, "connector-modes.json"), maxDescriptorSize)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var modes connectorModes
	if err := json.Unmarshal(data, &modes); err != nil {
		return nil, err
	}
	if err := validateConnectorModes(slug, modes); err != nil {
		return nil, err
	}
	slices.Sort(modes)
	return modes, nil
}
