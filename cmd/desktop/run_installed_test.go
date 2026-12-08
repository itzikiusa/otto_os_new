package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/config"
)

func TestInstalledEntryCapturesTrustedSourcesOnceWithoutOpeningProfile(t *testing.T) {
	f := launchFixture(t)
	calls := map[string]int{}
	env := []string{"HOME=" + f.input.Home, "OTTO_DATA_DIR=" + f.input.Config.DataDir, "OTTO_LOG_DIR=" + f.input.Config.LogDir, "OTTO_PORT=+17701", "OTTO_PORT=7700"}
	sources := installedEntrySources{
		Executable:  func() (string, error) { calls["executable"]++; return f.input.Executable, nil },
		Home:        func() (string, error) { calls["home"]++; return f.input.Home, nil },
		Environment: func() []string { calls["environment"]++; return env },
		UID:         func() int { calls["uid"]++; return int(f.input.UID) },
		Config: func(home string, lookup func(string) (string, bool)) config.Config {
			calls["config"]++
			if home != f.input.Home {
				t.Fatal("foreign home")
			}
			return config.LoadCaptured(home, lookup)
		},
	}
	got, err := captureInstalledStartup(context.Background(), sources)
	if err != nil {
		t.Fatal(err)
	}
	if got.Executable != f.input.Executable || got.Home != f.input.Home || got.UID != f.input.UID || got.Config.DataDir != f.input.Config.DataDir || got.Config.Port != 17701 || got.Manifest != nil {
		t.Fatal("captured identity drift", got.Config)
	}
	for _, name := range []string{"executable", "home", "environment", "uid", "config"} {
		if calls[name] != 1 {
			t.Fatal("not captured once", name, calls)
		}
	}
	env[1] = "OTTO_DATA_DIR=/changed"
	if got.Config.DataDir != f.input.Config.DataDir {
		t.Fatal("borrowed ambient environment")
	}
	if _, err = os.Stat(f.input.Config.DataDir); !os.IsNotExist(err) {
		t.Fatal("capture mutated profile", err)
	}
}
func TestInstalledStartupReadsExactBundledManifestBeforeAnyProfileOrNativeWork(t *testing.T) {
	f := launchFixture(t)
	manifest := installedBundleManifestPath(f.input.Executable)
	if _, err := prepareInstalledStartup(context.Background(), f.input); err == nil {
		t.Fatal("missing actual manifest bypassed by in-memory bytes")
	}
	if err := os.WriteFile(manifest, f.input.Manifest, 0644); err != nil {
		t.Fatal(err)
	}
	input := f.input
	input.Manifest = []byte("ignored caller bytes")
	plan, err := prepareInstalledStartup(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if plan.HostOptions.Peer == nil || plan.HostOptions.Peer.Desktop.Path != f.input.Executable || plan.HostOptions.APIOrigin != "http://127.0.0.1:17700" {
		t.Fatal("not verified actual bundle")
	}
	for _, path := range []string{f.input.Config.DataDir, f.input.Config.LogDir} {
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("preparation wrote profile", err)
		}
	}
	for _, raw := range []string{"not JSON", `{"schema":1,"version":"x","files":[]}`} {
		if err = os.WriteFile(manifest, []byte(raw), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err = prepareInstalledStartup(context.Background(), input); err == nil {
			t.Fatal("malformed on-disk manifest accepted")
		}
	}
	if err = os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(filepath.Dir(f.input.Executable), "ottod"), manifest); err != nil {
		t.Fatal(err)
	}
	if _, err = prepareInstalledStartup(context.Background(), input); err == nil {
		t.Fatal("symlink manifest accepted")
	}
	if _, err = os.Stat(f.input.Config.DataDir); !os.IsNotExist(err) {
		t.Fatal("rejected manifest mutated profile", err)
	}
}
func TestInstalledReadonlyRunnerFailureIsQuietOnStdoutAndDoesNotStartAnything(t *testing.T) {
	f := launchFixture(t)
	var stdout, stderr bytes.Buffer
	sources := installedEntrySources{Executable: func() (string, error) { return f.input.Executable, nil }, Home: func() (string, error) { return f.input.Home, nil }, Environment: func() []string {
		return []string{"OTTO_DATA_DIR=" + f.input.Config.DataDir, "OTTO_LOG_DIR=" + f.input.Config.LogDir}
	}, UID: func() int { return int(f.input.UID) }, Config: config.LoadCaptured}
	if code := runInstalledWithSources(context.Background(), &stdout, &stderr, sources); code != 1 {
		t.Fatal("missing manifest did not fail", code)
	}
	if stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "otto-desktop:") || !strings.Contains(stderr.String(), installedBundleManifestName) {
		t.Fatal("unclean failure output", stdout.String(), stderr.String())
	}
	if _, err := os.Stat(f.input.Config.DataDir); !os.IsNotExist(err) {
		t.Fatal("failed noarg startup created profile", err)
	}
	sources.Executable = func() (string, error) { return "", errors.New("synthetic executable capture failure") }
	stdout.Reset()
	stderr.Reset()
	if code := runInstalledWithSources(context.Background(), &stdout, &stderr, sources); code != 1 || !strings.Contains(stderr.String(), "synthetic executable capture failure") {
		t.Fatal("capture failure lost")
	}
}
func TestInstalledStartupCancellationAndConstructorValidationAreInert(t *testing.T) {
	f := launchFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := prepareInstalledStartup(ctx, f.input); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled read accepted", err)
	}
	if _, err := captureInstalledStartup(context.Background(), installedEntrySources{}); err == nil {
		t.Fatal("nil trusted capture sources accepted")
	}
	if err := runPreparedInstalled(context.Background(), nil); err == nil {
		t.Fatal("nil plan reached native construction")
	}
	if err := runPreparedInstalled(context.Background(), &installedLaunchPlan{}); err == nil {
		t.Fatal("incomplete plan reached native construction")
	}
	if _, err := os.Stat(f.input.Config.DataDir); !os.IsNotExist(err) {
		t.Fatal("invalid entry wrote profile", err)
	}
}
