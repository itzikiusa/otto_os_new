package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"otto/internal/config"
	"otto/internal/desktop/supervisor"
	"otto/internal/serdejson"
	"otto/internal/spa"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const installedBundleManifestName = "otto-bundle.json"
const installedRewriteLabel = "com.otto.rewrite.daemon"

// Runtime JSON belongs to Resources, not the reserved MacOS code directory.
// Keep captured aliases and every .. for actual OS resolution, as for UI.
func installedBundleManifestPath(executable string) string {
	return installedRawJoin(installedRawParent(executable), "../Resources/"+installedBundleManifestName)
}

type installedFileRecord struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
}
type installedBundleManifest struct {
	Schema  uint32                `json:"schema"`
	Version string                `json:"version"`
	Files   []installedFileRecord `json:"files"`
}
type installedLaunchInput struct {
	// Captured once by root, never a page DTO or later ambient environment lookup.
	Executable, Home string
	UID              uint32
	Config           config.Config
	Manifest         []byte
	FixtureLabel     string
	NoLaunchctl      bool
}
type installedLaunchPlan struct {
	Bundle             *supervisor.Bundle
	HostOptions        supervisor.HostOptions
	Assets             spa.AssetLoader
	StateDir           string
	WindowStateDataDir string
}

var installedFileSchema = serdejson.Schema{Name: "InstalledFileRecord", DenyUnknown: true, Fields: []serdejson.Field{{Name: "path", Kind: serdejson.String, Required: true}, {Name: "sha256", Kind: serdejson.String, Required: true}, {Name: "mode", Kind: serdejson.Uint32, Required: true}}}
var installedManifestSchema = serdejson.Schema{Name: "InstalledBundleManifest", DenyUnknown: true, Fields: []serdejson.Field{{Name: "schema", Kind: serdejson.Uint32, Required: true}, {Name: "version", Kind: serdejson.String, Required: true}, {Name: "files", Kind: serdejson.Array, Required: true, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &installedFileSchema}}}}

// prepareInstalledLaunch reads only explicit selected bundle files. It creates
// no Host, profile, descriptor, endpoint, launchd job, native window or token.
// Hash association is not a signing/release or live native identity certificate.
func prepareInstalledLaunch(ctx context.Context, in installedLaunchInput) (*installedLaunchPlan, error) {
	if ctx == nil {
		return nil, errors.New("installed preparation requires captured lifetime")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, path := range []string{in.Executable, in.Home, in.Config.DataDir, in.Config.LogDir} {
		if !filepath.IsAbs(path) {
			return nil, errors.New("installed launch requires captured absolute executable, HOME and rewrite profile paths")
		}
	}
	if in.Config.Port == 0 {
		return nil, errors.New("installed daemon requires its fixed captured loopback port")
	}
	origin := (&url.URL{Scheme: "http", Host: net.JoinHostPort(in.Config.Host, strconv.Itoa(int(in.Config.Port)))}).String()
	health, err := supervisor.NewHealthClient(origin)
	if err != nil {
		return nil, err
	}
	health.CloseIdleConnections()
	if _, err := serdejson.Parse(in.Manifest, installedManifestSchema); err != nil {
		return nil, err
	}
	var manifest installedBundleManifest
	if err = json.Unmarshal(in.Manifest, &manifest); err != nil {
		return nil, err
	}
	if manifest.Schema != 1 || manifest.Version == "" {
		return nil, errors.New("installed manifest requires schema1 and recorded build version")
	}
	parent := installedRawParent(in.Executable)
	files := make([]supervisor.Artifact, 0, len(manifest.Files))
	for _, record := range manifest.Files {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if !fs.ValidPath(record.Path) || record.Path == "." {
			return nil, errors.New("installed manifest contains invalid virtual artifact name")
		}
		sourceParent := parent
		if strings.HasPrefix(record.Path, "ui/") {
			// Keep the standard existing app assembler layout. Raw joining preserves
			// captured symlink/.. resolution before reaching the Resources sibling.
			sourceParent = installedRawJoin(parent, "../Resources")
		}
		files = append(files, supervisor.Artifact{Source: installedRawJoin(sourceParent, record.Path), Path: record.Path, SHA256: record.SHA256, Mode: fs.FileMode(record.Mode)})
	}
	bundle, err := supervisor.AssociateBundle(in.Executable, files)
	if err != nil {
		return nil, err
	}
	desktopHash, err := hashInstalledDesktop(ctx, in.Executable)
	if err != nil {
		return nil, err
	}
	records := make(map[string]supervisor.Artifact)
	for _, file := range bundle.Artifacts() {
		if name, ok := strings.CutPrefix(file.Path, "ui/"); ok {
			records[name] = file
		}
	}
	assets := spa.AssetLoader(func(name string) ([]byte, bool) {
		if !fs.ValidPath(name) || name == "." {
			return nil, false
		}
		file, ok := records[name]
		if !ok {
			return nil, false
		}
		return readInstalledAsset(file)
	})
	if index, ok := assets("index.html"); !ok || len(index) == 0 {
		return nil, errors.New("recorded installed UI index is missing, empty or changed")
	}
	daemonHash := ""
	for _, file := range bundle.Artifacts() {
		if file.Path == "ottod" {
			daemonHash = file.SHA256
		}
	}
	// The native client pins the actually DEPLOYED current generation, not the
	// byte-identical but unrelated bundled source path. The alias is resolved and
	// file/kernel-verified by desktopipc after actual supervisor generation choice.
	peer := supervisor.PeerDeployment{SocketPath: installedRawJoin(in.Config.DataDir, "desktop-ipc/host.sock"), Desktop: supervisor.PeerArtifact{Path: in.Executable, SHA256: desktopHash}, Daemon: supervisor.PeerArtifact{Path: installedRawJoin(in.Config.DataDir, "bin/current/ottod"), SHA256: daemonHash}, AllowWailsNativeOrigin: true}
	for _, file := range bundle.Artifacts() {
		if file.Path == "otto-pty-holder" {
			peer.PTYHolder = supervisor.PeerArtifact{Path: installedRawJoin(in.Config.DataDir, "bin/current/otto-pty-holder"), SHA256: file.SHA256}
		}
	}
	label := installedRewriteLabel
	if in.FixtureLabel != "" {
		suffix, ok := strings.CutPrefix(in.FixtureLabel, "com.otto.fixture.")
		if !ok || suffix == "" || strings.ContainsAny(suffix, "/\\") || strings.Contains(in.FixtureLabel, "..") {
			return nil, errors.New("fixture launchd label must use com.otto.fixture.* namespace")
		}
		label = in.FixtureLabel
	}
	host := supervisor.HostOptions{Bundle: bundle, Home: in.Home, DataDir: in.Config.DataDir, LogDir: in.Config.LogDir, Label: label, APIOrigin: origin, AppVersion: manifest.Version, UID: in.UID, Peer: &peer}
	if in.NoLaunchctl {
		host.Commands = supervisor.CommandRunnerFunc(func(context.Context, ...string) (supervisor.CommandResult, error) {
			return supervisor.CommandResult{}, fmt.Errorf("launchctl disabled by isolated fixture supervisor mode: %w", context.Canceled)
		})
	}
	return &installedLaunchPlan{Bundle: bundle, HostOptions: host, Assets: assets, StateDir: installedRawJoin(in.Config.DataDir, "desktop"), WindowStateDataDir: in.Config.DataDir}, nil
}

func installedRawParent(path string) string {
	at := strings.LastIndexByte(path, '/')
	if at == 0 {
		return "/"
	}
	return path[:at]
}
func installedRawJoin(parent, child string) string {
	if strings.HasSuffix(parent, "/") {
		return parent + child
	}
	return parent + "/" + child
}

type installedContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r installedContextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(b)
}
func hashInstalledDesktop(ctx context.Context, path string) (string, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0111 == 0 {
		return "", errors.New("captured installed desktop is not an executable regular file")
	}
	h := sha256.New()
	if _, err = io.Copy(h, installedContextReader{ctx, file}); err != nil {
		return "", err
	}
	after, err := file.Stat()
	if err != nil {
		return "", err
	}
	current, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(before, after) || !os.SameFile(before, current) || before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return "", errors.New("captured installed desktop changed during hashing")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func readInstalledAsset(selected supervisor.Artifact) ([]byte, bool) {
	file, err := os.OpenFile(selected.Source, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		return nil, false
	}
	h := sha256.Sum256(raw)
	if hex.EncodeToString(h[:]) != selected.SHA256 {
		return nil, false
	}
	return raw, true
}
