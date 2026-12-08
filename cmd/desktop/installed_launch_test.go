package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/config"
	"otto/internal/desktop/supervisor"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type installedLaunchFixture struct {
	root     string
	input    installedLaunchInput
	manifest installedBundleManifest
}

func launchFixture(t *testing.T) *installedLaunchFixture {
	t.Helper()
	root := t.TempDir()
	bundle := filepath.Join(root, "Otto.app", "Contents", "MacOS")
	resources := filepath.Join(root, "Otto.app", "Contents", "Resources")
	if err := os.MkdirAll(filepath.Join(resources, "ui", "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(bundle, "Otto")
	if err := os.WriteFile(exe, []byte("private inert desktop; never executed"), 0755); err != nil {
		t.Fatal(err)
	}
	manifest := installedBundleManifest{Schema: 1, Version: "fixture"}
	for _, name := range []string{"ottod", "otto-sql-ast", "ui/index.html", "ui/assets/app-12345678.js"} {
		raw := []byte("private inert " + name)
		mode := uint32(0755)
		if name == "ui/index.html" {
			raw = []byte("<!doctype html><title>Recorded UI</title>")
			mode = 0644
		} else if name == "ui/assets/app-12345678.js" {
			mode = 0644
		}
		sourceRoot := bundle
		if strings.HasPrefix(name, "ui/") {
			sourceRoot = resources
		}
		if err := os.WriteFile(filepath.Join(sourceRoot, name), raw, os.FileMode(mode)); err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(raw)
		manifest.Files = append(manifest.Files, installedFileRecord{Path: name, SHA256: hex.EncodeToString(hash[:]), Mode: mode})
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "private-home")
	cfg := config.Config{DataDir: home + "/Library/Application Support/Otto Rewrite", LogDir: home + "/Library/Logs/Otto Rewrite", Host: "127.0.0.1", Port: config.DefaultPort}
	return &installedLaunchFixture{root, installedLaunchInput{Executable: exe, Home: home, UID: uint32(os.Getuid()), Config: cfg, Manifest: encoded}, manifest}
}
func TestInstalledEntrySelectionPreservesExplicitDevelopment(t *testing.T) {
	mode, args := selectDesktopEntry(nil)
	if mode != desktopEntryInstalled || len(args) != 0 {
		t.Fatal("noargs not installed")
	}
	for _, original := range [][]string{{"--help"}, {"--version"}, {"--data-dir", "/private/isolated"}, {"--data-dir", "--development"}, {"unexpected"}} {
		mode, args = selectDesktopEntry(original)
		if mode != desktopEntryDevelopment || len(args) != len(original) {
			t.Fatal("existing explicitdevelopment arguments changed")
		}
		if len(args) > 0 {
			args[0] = "changed"
			if original[0] == "changed" {
				t.Fatal("argument storage was borrowed")
			}
		}
	}
}
func TestInstalledEntrySelectionTreatsMacOSPSNAsInstalled(t *testing.T) {
	const psn = "-psn_0_1234567"
	for _, tc := range []struct {
		name string
		args []string
		mode desktopEntryMode
		want []string
	}{
		{"leading PSN only", []string{psn}, desktopEntryInstalled, nil},
		{"nonzero high word", []string{"-psn_12_34567890"}, desktopEntryInstalled, nil},
		{"leading with explicit flag", []string{psn, "--data-dir", "/private/isolated"}, desktopEntryDevelopment, []string{"--data-dir", "/private/isolated"}},
		{"PSN-like flag value", []string{"--data-dir", psn}, desktopEntryDevelopment, []string{"--data-dir", psn}},
		{"real PSN then PSN-like value", []string{psn, "--data-dir", psn}, desktopEntryDevelopment, []string{"--data-dir", psn}},
		{"PSN-like value after terminator", []string{"--", psn}, desktopEntryDevelopment, []string{"--", psn}},
		{"real PSN then terminator", []string{psn, "--", psn}, desktopEntryDevelopment, []string{"--", psn}},
		{"only the first PSN is consumed", []string{psn, psn}, desktopEntryDevelopment, []string{psn}},
		{"missing both words", []string{"-psn_"}, desktopEntryDevelopment, []string{"-psn_"}},
		{"missing low word", []string{"-psn_0_"}, desktopEntryDevelopment, []string{"-psn_0_"}},
		{"missing high word", []string{"-psn__1"}, desktopEntryDevelopment, []string{"-psn__1"}},
		{"invalid digits", []string{"-psn_0_abc"}, desktopEntryDevelopment, []string{"-psn_0_abc"}},
		{"extra word", []string{"-psn_0_1_2"}, desktopEntryDevelopment, []string{"-psn_0_1_2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, args := selectDesktopEntry(tc.args)
			if mode != tc.mode || !slices.Equal(args, tc.want) {
				t.Fatalf("selectDesktopEntry(%q) = (%v, %q), want (%v, %q)", tc.args, mode, args, tc.mode, tc.want)
			}
		})
	}
}
func TestInstalledLaunchUsesRecordedBundleAndCapturedRewriteFacts(t *testing.T) {
	f := launchFixture(t)
	plan, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.HostOptions.Peer == nil {
		t.Fatal("supervisor peer generation authority missing")
	}
	if plan.HostOptions.Label != "com.otto.rewrite.daemon" || plan.HostOptions.APIOrigin != "http://127.0.0.1:17700" || plan.HostOptions.Home != f.input.Home || plan.HostOptions.DataDir != f.input.Config.DataDir || plan.HostOptions.LogDir != f.input.Config.LogDir || plan.HostOptions.AppVersion != "fixture" {
		t.Fatal("captured defaults changed", plan.HostOptions)
	}
	for _, artifact := range plan.Bundle.Artifacts() {
		if strings.HasPrefix(artifact.Path, "ui/") && artifact.Source != filepath.Dir(f.input.Executable)+"/../Resources/"+artifact.Path {
			t.Fatal("UI source does not use raw standard Resources layout", artifact.Source)
		}
	}
	if plan.Bundle.DaemonPath() != filepath.Dir(f.input.Executable)+"/ottod" || plan.HostOptions.Bundle != plan.Bundle {
		t.Fatal("not actual sibling bundle")
	}
	if plan.HostOptions.Peer.Daemon.Path != f.input.Config.DataDir+"/bin/current/ottod" || plan.HostOptions.Peer.Daemon.SHA256 != f.manifest.Files[0].SHA256 {
		t.Fatal("native client did not pin deployed daemon generation")
	}
	if plan.StateDir != f.input.Config.DataDir+"/desktop" || plan.HostOptions.Peer.SocketPath != f.input.Config.DataDir+"/desktop-ipc/host.sock" || plan.HostOptions.Peer.Desktop.Path != f.input.Executable || !plan.HostOptions.Peer.AllowWailsNativeOrigin {
		t.Fatal("private peer facts changed")
	}
	raw, ok := plan.Assets("index.html")
	if !ok || string(raw) != "<!doctype html><title>Recorded UI</title>" {
		t.Fatal("recorded index unavailable")
	}
	raw[0] = 'X'
	again, ok := plan.Assets("index.html")
	if !ok || again[0] != '<' {
		t.Fatal("borrowed asset bytes mutated future lookup")
	}
	for _, name := range []string{"../otto.db", "/index.html", "unrecorded.js", "ui/index.html", "assets/../index.html"} {
		if _, ok := plan.Assets(name); ok {
			t.Fatal("unrecorded virtual name served", name)
		}
	}
	if _, err = os.Stat(f.input.Config.DataDir); !os.IsNotExist(err) {
		t.Fatal("prepare mutated profile")
	}
	if err = plan.Bundle.Verify(); err != nil {
		t.Fatal(err)
	}
}
func TestInstalledManifestRejectsIncompleteMixedOrUntrustedRecords(t *testing.T) {
	f := launchFixture(t)
	for _, mutate := range []func(*installedBundleManifest){
		func(m *installedBundleManifest) { m.Schema = 2 }, func(m *installedBundleManifest) { m.Version = "" },
		func(m *installedBundleManifest) { m.Files = m.Files[1:] }, func(m *installedBundleManifest) { m.Files = m.Files[:2] },
		func(m *installedBundleManifest) {
			m.Files[0].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		},
		func(m *installedBundleManifest) { m.Files[0].Path = "../ottod" }, func(m *installedBundleManifest) { m.Files[0].Path = "/tmp/ottod" },
		func(m *installedBundleManifest) { m.Files = append(m.Files, m.Files[0]) }, func(m *installedBundleManifest) { m.Files[0].Mode = 0644 },
	} {
		m := f.manifest
		m.Files = append([]installedFileRecord(nil), m.Files...)
		mutate(&m)
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		input := f.input
		input.Manifest = raw
		if plan, err := prepareInstalledLaunch(context.Background(), input); err == nil || plan != nil {
			t.Fatal("invalid selectedmanifest accepted")
		}
	}
	for _, raw := range []string{`{"schema":1,"version":"fixture","files":[],"unknown":true}`, `{"schema":1.0,"version":"fixture","files":[]}`, `null`, `{"schema":1,"version":"\ud800","files":[]}`} {
		input := f.input
		input.Manifest = []byte(raw)
		if _, err := prepareInstalledLaunch(context.Background(), input); err == nil {
			t.Fatal("strict metadata accepted invalid shape")
		}
	}
}
func TestInstalledRecordedAssetMutationFailsLookup(t *testing.T) {
	f := launchFixture(t)
	plan, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(f.root, "Otto.app", "Contents", "Resources", "ui", "assets", "app-12345678.js"), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := plan.Assets("assets/app-12345678.js"); ok {
		t.Fatal("mutated recorded bytes served")
	}
	if err = os.WriteFile(filepath.Join(f.root, "Otto.app", "Contents", "Resources", "ui", "unlisted.js"), []byte("unlisted"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, ok := plan.Assets("unlisted.js"); ok {
		t.Fatal("unrecorded file served")
	}
}
func TestInstalledDesktopOnlyUpdateChangesDeploymentIdentity(t *testing.T) {
	f := launchFixture(t)
	before, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	beforeGeneration := installedPlanGeneration(t, before)
	if err = os.WriteFile(f.input.Executable, []byte("new inert native executable only"), 0755); err != nil {
		t.Fatal(err)
	}
	after, err := prepareInstalledLaunch(context.Background(), f.input)
	if err != nil {
		t.Fatal(err)
	}
	afterGeneration := installedPlanGeneration(t, after)
	if beforeGeneration == afterGeneration || before.HostOptions.Peer.Desktop.SHA256 == after.HostOptions.Peer.Desktop.SHA256 {
		t.Fatal("persistent peer generation ignored native-only update")
	}
	if before.Bundle.Artifacts()[0].SHA256 != after.Bundle.Artifacts()[0].SHA256 {
		t.Fatal("fixture unexpectedly changed helper/UI")
	}
	reversed := f.manifest
	reversed.Files = append([]installedFileRecord(nil), f.manifest.Files...)
	for i, j := 0, len(reversed.Files)-1; i < j; i, j = i+1, j-1 {
		reversed.Files[i], reversed.Files[j] = reversed.Files[j], reversed.Files[i]
	}
	encoded, err := json.Marshal(reversed)
	if err != nil {
		t.Fatal(err)
	}
	input := f.input
	input.Manifest = encoded
	reordered, err := prepareInstalledLaunch(context.Background(), input)
	if err != nil || afterGeneration != installedPlanGeneration(t, reordered) {
		t.Fatal("recordorder became deployment identity", err)
	}
}
func TestInstalledLaunchPreservesCapturedAliasAndRejectsInvalidAuthority(t *testing.T) {
	f := launchFixture(t)
	if err := os.Mkdir(filepath.Join(filepath.Dir(f.input.Executable), "deep"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(f.input.Executable), "deep"), filepath.Join(f.root, "alias")); err != nil {
		t.Fatal(err)
	}
	input := f.input
	input.Executable = f.root + "/alias/../Otto"
	plan, err := prepareInstalledLaunch(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Bundle.DaemonPath() != f.root+"/alias/../ottod" || plan.HostOptions.Peer.Desktop.Path != input.Executable {
		t.Fatal("captured alias cleaned before OS resolution")
	}
	for _, mutate := range []func(*installedLaunchInput){func(i *installedLaunchInput) { i.Home = "relative" }, func(i *installedLaunchInput) { i.Config.Port = 0 }, func(i *installedLaunchInput) { i.Config.Host = "0.0.0.0" }, func(i *installedLaunchInput) { i.Config.DataDir = "relative" }, func(i *installedLaunchInput) { i.Executable = "relative/Otto" }} {
		input = f.input
		mutate(&input)
		if _, err := prepareInstalledLaunch(context.Background(), input); err == nil {
			t.Fatal("untrusted capturedauthority accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := prepareInstalledLaunch(ctx, f.input); err == nil {
		t.Fatal("canceled preparation performed trusted capture")
	}
}

func installedPlanGeneration(t *testing.T, plan *installedLaunchPlan) string {
	t.Helper()
	options := plan.HostOptions
	options.Commands = supervisor.CommandRunnerFunc(func(context.Context, ...string) (supervisor.CommandResult, error) {
		t.Error("preparation executed native command")
		return supervisor.CommandResult{}, context.Canceled
	})
	host, err := supervisor.NewHost(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close(context.Background())
	return host.GenerationID()
}
