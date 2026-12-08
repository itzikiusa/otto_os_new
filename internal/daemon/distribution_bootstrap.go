package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"otto/internal/meta"
	"otto/internal/settings"
	"otto/internal/spa"
	"otto/internal/state"
)

const (
	envFirstPartyPluginDir              = "OTTO_FIRST_PARTY_PLUGIN_DIR"
	envFirstPartyCatalogBin             = "OTTO_FIRST_PARTY_CATALOG_BIN"
	envDesktopFirstPartyPluginDir       = "OTTO_DESKTOP_FIRST_PARTY_PLUGIN_DIR"
	envDesktopFirstPartyCatalogBin      = "OTTO_DESKTOP_FIRST_PARTY_CATALOG_BIN"
	envDesktopFirstPartyCatalogSHA      = "OTTO_DESKTOP_FIRST_PARTY_CATALOG_SHA256"
	envDesktopFirstPartySeedDir         = "OTTO_DESKTOP_FIRST_PARTY_SEED_DIR"
	envDesktopFirstPartySeedManifestSHA = "OTTO_DESKTOP_FIRST_PARTY_SEED_MANIFEST_SHA256"
	envDesktopFirstPartySeedBuildSHA    = "OTTO_DESKTOP_FIRST_PARTY_SEED_BUILD_SHA256"
	envDesktopFirstPartySeedUIABISHA    = "OTTO_DESKTOP_FIRST_PARTY_SEED_UI_ABI_SHA256"

	installedPluginABIPath             = "assets/otto-installed-plugin-abi.json"
	distributionSeedMaxResultBytes     = 32 * 1024
	distributionSeedMaxDiagnosticBytes = 8 * 1024
	distributionSeedTimeout            = 300 * time.Second
)

// DistributionReceipt carries the four pins emitted by the signed desktop
// supervisor from its sealed release capsule. A manifest found inside
// Directory cannot attest its own expected digest.
type DistributionReceipt struct {
	Directory       string
	ManifestSHA256  string
	BuildSHA256     string
	HostUIAbiSHA256 string
}

// ProfileDistribution matches crates/ottod/src/distribution_bootstrap.rs
// `ProfileDistribution` persisted under settings key `first_party_distribution_v1`.
type ProfileDistribution struct {
	ProfileExisted bool            `json:"profile_existed"`
	SeedComplete   bool            `json:"seed_complete"`
	Choices        map[string]bool `json:"choices"`
	DefaultRoute   string          `json:"default_route"`
	FailedManifest *string         `json:"failed_manifest"`
}

// DistributionChoices matches crates/otto-core/src/first_party_plugins/installer/distribution_seed.rs
// `DistributionChoices` sent to `otto-catalog seed-distribution` over stdin.
type DistributionChoices struct {
	Exists       bool            `json:"exists"`
	SeedComplete bool            `json:"seed_complete"`
	Choices      map[string]bool `json:"choices"`
	Legacy       map[string]bool `json:"legacy"`
	DefaultRoute string          `json:"default_route"`
}

// DistributionResult matches `otto-catalog seed-distribution` stdout JSON.
type DistributionResult struct {
	Choices        map[string]bool   `json:"choices"`
	DefaultRoute   string            `json:"default_route"`
	Blocked        map[string]string `json:"blocked"`
	Pending        map[string]string `json:"pending"`
	SeededVersions map[string]string `json:"seeded_versions"`
}

// DistributionCatalogRunner invokes the attested offline seed adoption step.
// Production uses the bundled `otto-catalog seed-distribution` helper; tests
// may supply a deterministic runner via BootOptions.DistributionCatalog.
type DistributionCatalogRunner func(
	ctx context.Context,
	receipt DistributionReceipt,
	version string,
	hostABI []byte,
	profile DistributionChoices,
) (DistributionResult, error)

type seedDistributionRequest struct {
	Version         string              `json:"version"`
	ManifestSHA256  string              `json:"manifest_sha256"`
	BuildSHA256     string              `json:"build_sha256"`
	HostUIAbiSHA256 string              `json:"host_ui_abi_sha256"`
	HostABI         string              `json:"host_abi"`
	Profile         DistributionChoices `json:"profile"`
}

type distributionAdoptOptions struct {
	Version    string
	LookupEnv  func(string) (string, bool)
	LoadHostUI func() ([]byte, bool, error)
	RunCatalog DistributionCatalogRunner
	Logger     *slog.Logger
}

// ManagedDistributionReceipt parses the four desktop-supplied release seed env
// variables. Explicit administrator plugin-dir or catalog-bin overrides bypass
// automatic release seed adoption cleanly.
func ManagedDistributionReceipt(lookup func(string) (string, bool)) *DistributionReceipt {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if _, overrideDir := lookup(envFirstPartyPluginDir); overrideDir {
		return nil
	}
	if _, overrideBin := lookup(envFirstPartyCatalogBin); overrideBin {
		return nil
	}
	dir, okDir := lookup(envDesktopFirstPartySeedDir)
	manifestSHA, okManifest := lookup(envDesktopFirstPartySeedManifestSHA)
	buildSHA, okBuild := lookup(envDesktopFirstPartySeedBuildSHA)
	abiSHA, okABI := lookup(envDesktopFirstPartySeedUIABISHA)
	if !okDir || !okManifest || !okBuild || !okABI {
		return nil
	}
	if dir == "" || manifestSHA == "" || buildSHA == "" || abiSHA == "" {
		return nil
	}
	return &DistributionReceipt{
		Directory:       dir,
		ManifestSHA256:  manifestSHA,
		BuildSHA256:     buildSHA,
		HostUIAbiSHA256: abiSHA,
	}
}

func lookupEnvFrom(env []string) func(string) (string, bool) {
	if env == nil {
		return os.LookupEnv
	}
	values := make(map[string]string, len(env))
	for i := range env {
		if key, val, ok := strings.Cut(env[i], "="); ok {
			values[key] = val
		}
	}
	return func(key string) (string, bool) {
		val, ok := values[key]
		return val, ok
	}
}

// distributionProfileExistedAt snapshots whether the profile database existed
// BEFORE SQLite open creates a new database file. Any non-NotExist error
// conservatively reports true so an existing profile is never treated as fresh.
func distributionProfileExistedAt(dbPath string) bool {
	_, err := os.Stat(dbPath)
	if err == nil {
		return true
	}
	return !os.IsNotExist(err)
}

func validLowerHexSHA256(value string) bool {
	if len(value) != 64 {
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

func sha256HexBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func saveProfileDistribution(ctx context.Context, repo *settings.SettingsRepo, state *ProfileDistribution) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("encode distribution state: %w", err)
	}
	if err := repo.Put(ctx, meta.FirstPartyDistributionKey, json.RawMessage(raw)); err != nil {
		return fmt.Errorf("save distribution state: %w", err)
	}
	return nil
}

// AdoptDistributionOnce executes profile-local, once-only adoption under the
// daemon's already-held profile lock, after opening SQLite and before serving
// HTTP. It persists the initial `{profile_existed, seed_complete: false}` row
// before invoking `otto-catalog` so an interrupted fresh install remains
// classified as fresh on retry.
func AdoptDistributionOnce(
	ctx context.Context,
	repo *settings.SettingsRepo,
	receipt DistributionReceipt,
	profileExisted bool,
	opts distributionAdoptOptions,
) error {
	if repo == nil {
		return errors.New("settings repository is required")
	}
	existing, err := repo.Get(ctx, meta.FirstPartyDistributionKey)
	if err != nil {
		return fmt.Errorf("read distribution state: %w", err)
	}
	var current ProfileDistribution
	if existing != nil {
		if err := json.Unmarshal(existing, &current); err != nil {
			return errors.New("invalid stored distribution state")
		}
	} else {
		current = ProfileDistribution{
			ProfileExisted: profileExisted,
			SeedComplete:   false,
			Choices:        nil,
			DefaultRoute:   "",
			FailedManifest: nil,
		}
		if err := saveProfileDistribution(ctx, repo, &current); err != nil {
			return err
		}
	}
	if current.SeedComplete || (current.FailedManifest != nil && *current.FailedManifest == receipt.ManifestSHA256) {
		return nil
	}
	if opts.LoadHostUI == nil {
		return errors.New("release seed adoption requires a host UI ABI loader")
	}
	hostABI, found, err := opts.LoadHostUI()
	if err != nil {
		return fmt.Errorf("load host UI ABI receipt: %w", err)
	}
	if !found || len(hostABI) == 0 {
		return errors.New("release seed adoption requires an embedded host UI receipt")
	}
	legacy := make(map[string]bool)
	if current.ProfileExisted && current.Choices == nil {
		slugs := meta.CanonicalFirstPartySlugs()
		legacy = make(map[string]bool, len(slugs))
		for i := range slugs {
			legacy[slugs[i]] = true
		}
	}
	profile := DistributionChoices{
		Exists:       current.ProfileExisted,
		SeedComplete: current.SeedComplete,
		Choices:      current.Choices,
		Legacy:       legacy,
		DefaultRoute: current.DefaultRoute,
	}
	version := opts.Version
	if version == "" {
		version = BuildVersion
	}
	runner := opts.RunCatalog
	if runner == nil {
		runner = func(
			runCtx context.Context,
			rec DistributionReceipt,
			ver string,
			abi []byte,
			prof DistributionChoices,
		) (DistributionResult, error) {
			return execCatalogSeed(runCtx, opts.LookupEnv, rec, ver, abi, prof, opts.Logger)
		}
	}
	result, adoptErr := adoptDistributionSeedChecked(ctx, receipt, version, hostABI, profile, opts.LookupEnv, runner)
	if adoptErr != nil {
		failed := receipt.ManifestSHA256
		current.FailedManifest = &failed
		if saveErr := saveProfileDistribution(ctx, repo, &current); saveErr != nil {
			return errors.Join(adoptErr, saveErr)
		}
		return adoptErr
	}
	current.SeedComplete = true
	current.Choices = result.Choices
	current.DefaultRoute = result.DefaultRoute
	current.FailedManifest = nil
	if err := saveProfileDistribution(ctx, repo, &current); err != nil {
		return err
	}
	if opts.Logger != nil {
		opts.Logger.Info(
			"distribution seed profile adopted",
			"seeded", len(result.SeededVersions),
			"blocked", len(result.Blocked),
			"pending", len(result.Pending),
		)
	}
	return nil
}

func adoptDistributionSeedChecked(
	ctx context.Context,
	receipt DistributionReceipt,
	version string,
	hostABI []byte,
	profile DistributionChoices,
	lookup func(string) (string, bool),
	runner DistributionCatalogRunner,
) (DistributionResult, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if _, overrideDir := lookup(envFirstPartyPluginDir); overrideDir {
		return DistributionResult{}, errors.New("invalid managed distribution seed configuration")
	}
	if !filepath.IsAbs(receipt.Directory) ||
		!validLowerHexSHA256(receipt.ManifestSHA256) ||
		!validLowerHexSHA256(receipt.BuildSHA256) ||
		!validLowerHexSHA256(receipt.HostUIAbiSHA256) {
		return DistributionResult{}, errors.New("invalid managed distribution seed configuration")
	}
	if !utf8.Valid(hostABI) {
		return DistributionResult{}, errors.New("invalid embedded UI ABI receipt")
	}
	if sha256HexBytes(hostABI) != receipt.HostUIAbiSHA256 {
		return DistributionResult{}, errors.New("host UI ABI receipt digest does not match signed seed pin")
	}
	result, err := runner(ctx, receipt, version, hostABI, profile)
	if err != nil {
		return DistributionResult{}, err
	}
	if result.Choices == nil {
		return DistributionResult{}, errors.New("invalid distribution seed installer result")
	}
	return result, nil
}

func (s *Server) runDistributionBootstrap(
	ctx context.Context,
	store *state.Store,
	selectedEnvironment []string,
	receipt DistributionReceipt,
	profileExisted bool,
) error {
	lookup := lookupEnvFrom(selectedEnvironment)
	logger := s.options.Logger
	if logger == nil {
		logger = slog.Default()
	}
	version := s.options.Version
	if version == "" {
		version = BuildVersion
	}
	loadABI := func() ([]byte, bool, error) {
		if s.options.Assets != nil {
			raw, ok := s.options.Assets(installedPluginABIPath)
			return raw, ok, nil
		}
		dir := s.options.UIAssetDir
		if dir == "" {
			if configured, ok := lookup("OTTO_UI_DIST_DIR"); ok && configured != "" {
				dir = configured
			}
		}
		if dir == "" {
			return nil, false, nil
		}
		assets, err := spa.NewDirectory(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, false, nil
			}
			return nil, false, err
		}
		defer func() { _ = assets.Close() }()
		raw, ok := assets.Load(installedPluginABIPath)
		return raw, ok, nil
	}
	return AdoptDistributionOnce(ctx, settings.New(store), receipt, profileExisted, distributionAdoptOptions{
		Version:    version,
		LookupEnv:  lookup,
		LoadHostUI: loadABI,
		RunCatalog: s.options.DistributionCatalog,
		Logger:     logger,
	})
}

func execCatalogSeed(
	ctx context.Context,
	lookup func(string) (string, bool),
	receipt DistributionReceipt,
	version string,
	hostABI []byte,
	profile DistributionChoices,
	logger *slog.Logger,
) (DistributionResult, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if _, ok := lookup(envFirstPartyPluginDir); ok {
		return DistributionResult{}, errors.New("invalid managed distribution seed configuration")
	}
	if _, ok := lookup(envFirstPartyCatalogBin); ok {
		return DistributionResult{}, errors.New("invalid managed distribution seed configuration")
	}
	activationRoot, okRoot := lookup(envDesktopFirstPartyPluginDir)
	if !okRoot || !filepath.IsAbs(activationRoot) {
		return DistributionResult{}, errors.New("managed first-party plugin directory is not configured")
	}
	catalogBin, okBin := lookup(envDesktopFirstPartyCatalogBin)
	catalogSHA, okSHA := lookup(envDesktopFirstPartyCatalogSHA)
	if !okBin || !filepath.IsAbs(catalogBin) || !okSHA || !validLowerHexSHA256(catalogSHA) {
		return DistributionResult{}, errors.New("bundled catalog helper is not configured")
	}
	verifiedBin, beforeInfo, err := verifyManagedCatalogExecutable(catalogBin, catalogSHA)
	if err != nil {
		return DistributionResult{}, err
	}
	payload, err := json.Marshal(seedDistributionRequest{
		Version:         version,
		ManifestSHA256:  receipt.ManifestSHA256,
		BuildSHA256:     receipt.BuildSHA256,
		HostUIAbiSHA256: receipt.HostUIAbiSHA256,
		HostABI:         string(hostABI),
		Profile:         profile,
	})
	if err != nil {
		return DistributionResult{}, errors.New("could not encode distribution seed request")
	}
	// Recheck the verified inode immediately before spawning to narrow TOCTOU.
	afterInfo, err := os.Lstat(verifiedBin)
	if err != nil || !os.SameFile(beforeInfo, afterInfo) || beforeInfo.Size() != afterInfo.Size() || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		return DistributionResult{}, errors.New("bundled catalog helper changed before execution")
	}
	runCtx, cancel := context.WithTimeout(ctx, distributionSeedTimeout)
	defer cancel()
	cmd := exec.CommandContext(
		runCtx,
		verifiedBin,
		"seed-distribution",
		"--root", activationRoot,
		"--seed-directory", receipt.Directory,
	)
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return DistributionResult{}, errors.New("could not attach distribution seed stdin")
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return DistributionResult{}, errors.New("could not attach distribution seed stdout")
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return DistributionResult{}, errors.New("could not attach distribution seed stderr")
	}
	if err := cmd.Start(); err != nil {
		return DistributionResult{}, errors.New("could not start verified distribution seed installer")
	}

	var (
		writeErr  error
		stdoutRaw []byte
		stdoutErr error
		stderrRaw []byte
		stderrErr error
		ioWait    sync.WaitGroup
	)
	ioWait.Add(3)
	go func() {
		defer ioWait.Done()
		_, writeErr = stdinPipe.Write(payload)
		closeErr := stdinPipe.Close()
		if writeErr == nil {
			writeErr = closeErr
		}
	}()
	go func() {
		defer ioWait.Done()
		stdoutRaw, stdoutErr = io.ReadAll(io.LimitReader(stdoutPipe, distributionSeedMaxResultBytes+1))
	}()
	go func() {
		defer ioWait.Done()
		stderrRaw, stderrErr = io.ReadAll(io.LimitReader(stderrPipe, distributionSeedMaxDiagnosticBytes))
	}()
	ioWait.Wait()
	waitErr := cmd.Wait()
	if waitErr != nil {
		if logger != nil {
			logger.Warn("distribution seed installer rejected the package set", "diagnostic_present", len(stderrRaw) > 0)
		}
		return DistributionResult{}, errors.New("the distribution seed set could not be adopted")
	}
	if writeErr != nil || stdoutErr != nil || stderrErr != nil || len(stdoutRaw) > distributionSeedMaxResultBytes {
		return DistributionResult{}, errors.New("invalid distribution seed installer response")
	}
	var result DistributionResult
	dec := json.NewDecoder(bytes.NewReader(stdoutRaw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&result); err != nil {
		return DistributionResult{}, errors.New("invalid distribution seed installer result")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return DistributionResult{}, errors.New("invalid distribution seed installer result")
	}
	if result.Choices == nil {
		return DistributionResult{}, errors.New("invalid distribution seed installer result")
	}
	return result, nil
}

func verifyManagedCatalogExecutable(path string, expectedSHA256 string) (string, os.FileInfo, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, errors.New("bundled catalog helper could not be found")
	}
	f, err := os.OpenFile(canonical, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", nil, errors.New("bundled catalog helper could not be opened")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, errors.New("bundled catalog helper must be a regular executable file")
	}
	perm := info.Mode().Perm()
	if perm&0111 == 0 || perm&0022 != 0 {
		return "", nil, errors.New("bundled catalog helper has unsafe permissions")
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if stat.Uid != 0 && int(stat.Uid) != os.Geteuid() {
			return "", nil, errors.New("bundled catalog helper has untrusted owner")
		}
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", nil, errors.New("bundled catalog helper digest could not be computed")
	}
	if hex.EncodeToString(h.Sum(nil)) != expectedSHA256 {
		return "", nil, errors.New("bundled catalog helper digest does not match signed pin")
	}
	return canonical, info, nil
}
