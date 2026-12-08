package supervisor

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"otto/internal/meta"
)

const (
	seedMetadataLimit = 64 * 1024
	seedABILimit      = 4 * 1024 * 1024
	seedArchiveLimit  = 192 * 1024 * 1024

	envFirstPartyPluginDir              = "OTTO_FIRST_PARTY_PLUGIN_DIR"
	envFirstPartyCatalogBin             = "OTTO_FIRST_PARTY_CATALOG_BIN"
	envDesktopFirstPartyPluginDir       = "OTTO_DESKTOP_FIRST_PARTY_PLUGIN_DIR"
	envDesktopFirstPartyCatalogBin      = "OTTO_DESKTOP_FIRST_PARTY_CATALOG_BIN"
	envDesktopFirstPartyCatalogSHA      = "OTTO_DESKTOP_FIRST_PARTY_CATALOG_SHA256"
	envDesktopFirstPartySeedDir         = "OTTO_DESKTOP_FIRST_PARTY_SEED_DIR"
	envDesktopFirstPartySeedManifestSHA = "OTTO_DESKTOP_FIRST_PARTY_SEED_MANIFEST_SHA256"
	envDesktopFirstPartySeedBuildSHA    = "OTTO_DESKTOP_FIRST_PARTY_SEED_BUILD_SHA256"
	envDesktopFirstPartySeedUIABISHA    = "OTTO_DESKTOP_FIRST_PARTY_SEED_UI_ABI_SHA256"

	defaultSeedBundleID  = "com.otto.app"
	expectedSeedPlatform = "darwin-aarch64"
	expectedSeedMinMacOS = "13.0"
)

var semverTagPattern = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// DistributionSeed holds a verified, profile-local release seed capsule staged
// under `<DataDir>/release-seeds/<manifest-sha256>` so launchd still has its
// sealed archives after a DMG is ejected.
type DistributionSeed struct {
	Directory       string
	ManifestSHA256  string
	BuildSHA256     string
	HostUIAbiSHA256 string
}

// Validate checks that a DistributionSeed carries an absolute directory path
// and three lowercase 64-hex SHA-256 digests.
func (d *DistributionSeed) Validate() error {
	if d == nil {
		return nil
	}
	if !filepath.IsAbs(d.Directory) ||
		!validDigest(d.ManifestSHA256) ||
		!validDigest(d.BuildSHA256) ||
		!validDigest(d.HostUIAbiSHA256) {
		return errors.New("invalid distribution seed receipt")
	}
	return nil
}

// Environment returns the four exact launchd environment pins read by ottod's
// startup distribution bootstrap.
func (d *DistributionSeed) Environment() map[string]string {
	if d == nil {
		return nil
	}
	return map[string]string{
		envDesktopFirstPartySeedDir:         d.Directory,
		envDesktopFirstPartySeedManifestSHA: d.ManifestSHA256,
		envDesktopFirstPartySeedBuildSHA:    d.BuildSHA256,
		envDesktopFirstPartySeedUIABISHA:    d.HostUIAbiSHA256,
	}
}

// StageDistributionSeedOptions configures offline capsule verification and
// staging from a signed macOS `.app` bundle into a profile's `release-seeds/`.
type StageDistributionSeedOptions struct {
	AppBundleDir string
	ProfileDir   string
	AppVersion   string
	BundleID     string
	VerifyBundle func(appDir string) error
}

type seedDistributionManifest struct {
	Schema          uint32                       `json:"schema"`
	AppVersion      string                       `json:"app_version"`
	BundleID        string                       `json:"bundle_id"`
	BuildSHA256     string                       `json:"build_sha256"`
	HostUIAbiSHA256 string                       `json:"host_ui_abi_sha256"`
	Platform        string                       `json:"platform"`
	MinimumMacOS    string                       `json:"minimum_macos"`
	Preset          string                       `json:"preset"`
	Seeds           map[string]seedArchiveRecord `json:"seeds"`
}

type seedArchiveRecord struct {
	Archive string `json:"archive"`
	SHA256  string `json:"sha256"`
	Bytes   uint64 `json:"bytes"`
	Tag     string `json:"tag"`
	Commit  string `json:"commit"`
}

type seedHostBuildReceipt struct {
	Schema          uint32            `json:"schema"`
	AppVersion      string            `json:"app_version"`
	HostUIAbiSHA256 string            `json:"host_ui_abi_sha256"`
	PayloadSHA256   map[string]string `json:"payload_sha256"`
}

// StageDistributionSeed mirrors apps/desktop/src-tauri/src/supervisor/distribution_seed.rs
// `stage_capsule`: validates a sealed Full or Basic release capsule inside
// `Contents/Resources/first-party-seed/`, copies its verified archives into
// `<ProfileDir>/release-seeds/<manifest-sha256>`, and returns the launchd pins.
//
// When `Contents/Resources/first-party-seed` is absent (neutral updater bundle
// or dev build), it returns (nil, nil) cleanly.
func StageDistributionSeed(opts StageDistributionSeedOptions) (*DistributionSeed, error) {
	if opts.AppBundleDir == "" || !filepath.IsAbs(opts.AppBundleDir) {
		return nil, errors.New("absolute app bundle path is required")
	}
	if opts.ProfileDir == "" || !filepath.IsAbs(opts.ProfileDir) {
		return nil, errors.New("absolute profile directory is required")
	}
	if opts.AppVersion == "" {
		return nil, errors.New("app version is required")
	}
	if opts.VerifyBundle == nil {
		return nil, errors.New("bundle seal verifier is required")
	}
	bundleID := opts.BundleID
	if bundleID == "" {
		bundleID = defaultSeedBundleID
	}

	resources := filepath.Join(opts.AppBundleDir, "Contents", "Resources")
	source := filepath.Join(resources, "first-party-seed")
	sourceInfo, err := os.Lstat(source)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !sourceInfo.IsDir() {
		return nil, errors.New("expected a real release seed directory")
	}

	manifestPath := filepath.Join(source, "distribution.json")
	buildPath := filepath.Join(resources, "otto-host-build.json")
	abiPath := filepath.Join(resources, "otto-installed-plugin-abi.json")

	manifestBody, err := readBoundedRegular(manifestPath, seedMetadataLimit)
	if err != nil {
		return nil, fmt.Errorf("read distribution manifest: %w", err)
	}
	buildBody, err := readBoundedRegular(buildPath, seedMetadataLimit)
	if err != nil {
		return nil, fmt.Errorf("read host build receipt: %w", err)
	}
	abiBody, err := readBoundedRegular(abiPath, seedABILimit)
	if err != nil {
		return nil, fmt.Errorf("read host UI ABI receipt: %w", err)
	}
	if err := opts.VerifyBundle(opts.AppBundleDir); err != nil {
		return nil, fmt.Errorf("verify release bundle: %w", err)
	}
	// Re-read after bundle seal check to defeat TOCTOU swaps between read and verify.
	manifestAfter, err := readBoundedRegular(manifestPath, seedMetadataLimit)
	if err != nil || !bytes.Equal(manifestAfter, manifestBody) {
		return nil, errors.New("release seed metadata changed during bundle verification")
	}
	buildAfter, err := readBoundedRegular(buildPath, seedMetadataLimit)
	if err != nil || !bytes.Equal(buildAfter, buildBody) {
		return nil, errors.New("release seed metadata changed during bundle verification")
	}
	abiAfter, err := readBoundedRegular(abiPath, seedABILimit)
	if err != nil || !bytes.Equal(abiAfter, abiBody) {
		return nil, errors.New("release seed metadata changed during bundle verification")
	}

	var manifest seedDistributionManifest
	if err := decodeStrictJSON(manifestBody, &manifest); err != nil {
		return nil, fmt.Errorf("parse distribution manifest: %w", err)
	}
	var build seedHostBuildReceipt
	if err := decodeStrictJSON(buildBody, &build); err != nil {
		return nil, fmt.Errorf("parse host build receipt: %w", err)
	}

	abiSHA := digest(abiBody)
	buildSHA := digest(buildBody)
	if manifest.Schema != 1 ||
		manifest.AppVersion != opts.AppVersion ||
		manifest.BundleID != bundleID ||
		manifest.Platform != expectedSeedPlatform ||
		manifest.MinimumMacOS != expectedSeedMinMacOS ||
		manifest.BuildSHA256 != buildSHA ||
		manifest.HostUIAbiSHA256 != abiSHA ||
		build.Schema != 1 ||
		build.AppVersion != opts.AppVersion ||
		build.HostUIAbiSHA256 != abiSHA ||
		len(build.PayloadSHA256) != 3 {
		return nil, errors.New("distribution seed does not match this signed app build and UI ABI")
	}
	for _, key := range []string{"ottod", "desktop", "otto-catalog"} {
		if sha, ok := build.PayloadSHA256[key]; !ok || !validDigest(sha) {
			return nil, errors.New("distribution seed does not match this signed app build and UI ABI")
		}
	}

	var required []string
	switch manifest.Preset {
	case "basic":
		required = []string{"threads", "agents"}
	case "full":
		required = meta.CanonicalFirstPartySlugs()
	default:
		return nil, errors.New("invalid release seed preset")
	}
	if len(manifest.Seeds) != len(required) {
		return nil, errors.New("release seed inventory does not match the signed preset")
	}
	for i := range required {
		if _, ok := manifest.Seeds[required[i]]; !ok {
			return nil, errors.New("release seed inventory does not match the signed preset")
		}
	}
	for slug, seed := range manifest.Seeds {
		if seed.Archive != expectedSeedArchive(slug) ||
			!validDigest(seed.SHA256) ||
			seed.Bytes == 0 || seed.Bytes > seedArchiveLimit ||
			!validHexLength(seed.Commit, 40) ||
			!semverTagPattern.MatchString(seed.Tag) {
			return nil, errors.New("invalid signed seed metadata")
		}
	}

	canonicalProfile, err := filepath.EvalSymlinks(opts.ProfileDir)
	if err != nil {
		return nil, fmt.Errorf("resolve profile directory: %w", err)
	}
	parent := filepath.Join(canonicalProfile, "release-seeds")
	if err := os.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if err := requireRealSeedDirectory(parent); err != nil {
		return nil, err
	}

	manifestSHA := digest(manifestBody)
	targetDir := filepath.Join(parent, manifestSHA)
	verifyCached := func() error {
		if err := requireRealSeedDirectory(targetDir); err != nil {
			return err
		}
		cachedManifest, err := readBoundedRegular(filepath.Join(targetDir, "distribution.json"), seedMetadataLimit)
		if err != nil || !bytes.Equal(cachedManifest, manifestBody) {
			return errors.New("staged release seed manifest differs from the verified bundle")
		}
		for _, seed := range manifest.Seeds {
			if err := verifySeedArchive(filepath.Join(targetDir, seed.Archive), seed); err != nil {
				return err
			}
		}
		return nil
	}

	if _, err := os.Lstat(targetDir); err == nil {
		if err := verifyCached(); err != nil {
			return nil, err
		}
	} else if os.IsNotExist(err) {
		incoming, err := os.MkdirTemp(parent, ".seed-stage-")
		if err != nil {
			return nil, err
		}
		published := false
		defer func() {
			if !published {
				_ = os.RemoveAll(incoming)
			}
		}()
		if err := os.Chmod(incoming, 0700); err != nil {
			return nil, err
		}
		for _, seed := range manifest.Seeds {
			srcPath := filepath.Join(source, seed.Archive)
			dstPath := filepath.Join(incoming, seed.Archive)
			if err := copyVerifiedSeedArchive(srcPath, dstPath, seed); err != nil {
				return nil, err
			}
		}
		markerPath := filepath.Join(incoming, "distribution.json")
		if err := atomicWrite(markerPath, manifestBody, 0400); err != nil {
			return nil, err
		}
		if err := syncDirectory(incoming); err != nil {
			return nil, err
		}
		if err := os.Rename(incoming, targetDir); err != nil {
			// A concurrent supervisor setup may have published this exact digest.
			if verifyErr := verifyCached(); verifyErr != nil {
				return nil, err
			}
		} else {
			published = true
			if err := syncDirectory(parent); err != nil {
				return nil, err
			}
		}
	} else {
		return nil, err
	}

	return &DistributionSeed{
		Directory:       targetDir,
		ManifestSHA256:  manifestSHA,
		BuildSHA256:     manifest.BuildSHA256,
		HostUIAbiSHA256: abiSHA,
	}, nil
}

func expectedSeedArchive(slug string) string {
	target := "darwin-arm64"
	if slug == "home" {
		target = "ui"
	}
	return fmt.Sprintf("otto-plugin-%s-%s.tar.gz", slug, target)
}

func validHexLength(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func requireRealSeedDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return errors.New("expected a real release seed staging directory")
	}
	return nil
}

func readBoundedRegular(path string, maxBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("expected a bounded regular release seed input")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) != info.Size() {
		return nil, errors.New("release seed metadata changed while reading")
	}
	return raw, nil
}

func verifySeedArchive(path string, seed seedArchiveRecord) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != seed.Bytes {
		return errors.New("release seed archive digest or size does not match the sealed receipt")
	}
	h := sha256.New()
	written, err := io.Copy(h, io.LimitReader(f, int64(seed.Bytes)+1))
	if err != nil {
		return err
	}
	if uint64(written) != seed.Bytes || hex.EncodeToString(h.Sum(nil)) != seed.SHA256 {
		return errors.New("release seed archive digest or size does not match the sealed receipt")
	}
	return nil
}

func copyVerifiedSeedArchive(srcPath string, dstPath string, seed seedArchiveRecord) error {
	src, err := os.OpenFile(srcPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	before, err := src.Stat()
	if err != nil || !before.Mode().IsRegular() || uint64(before.Size()) != seed.Bytes {
		return errors.New("release seed archive digest or size does not match the sealed receipt")
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, int64(seed.Bytes)+1))
	after, statErr := src.Stat()
	chmodErr := dst.Chmod(0400)
	syncErr := dst.Sync()
	closeErr := dst.Close()
	if err := errors.Join(copyErr, statErr, chmodErr, syncErr, closeErr); err != nil {
		return err
	}
	if uint64(written) != seed.Bytes ||
		hex.EncodeToString(h.Sum(nil)) != seed.SHA256 ||
		!os.SameFile(before, after) ||
		before.Size() != after.Size() ||
		!before.ModTime().Equal(after.ModTime()) {
		return errors.New("release seed archive digest or size does not match the sealed receipt")
	}
	return nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}
