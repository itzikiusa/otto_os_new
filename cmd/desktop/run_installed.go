package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"

	"otto/internal/config"
	"otto/internal/desktop/app"
	"otto/internal/desktop/supervisor"
)

// These are trusted readonly startup sources, not page callbacks or alternate
// native executors. Capture each once; all effects remain in the concrete run.
type installedEntrySources struct {
	Executable  func() (string, error)
	Home        func() (string, error)
	Environment func() []string
	UID         func() int
	Config      func(string, func(string) (string, bool)) config.Config
}

func installedHome() (string, error) {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		return home, nil
	}
	// Match the source dirs/account fallback without selecting an original Otto
	// profile or silently turning missing HOME into the process working directory.
	account, lookupErr := user.Current()
	if lookupErr == nil && account.HomeDir != "" {
		return account.HomeDir, nil
	}
	return "", errors.Join(err, lookupErr, errors.New("installed desktop HOME unavailable"))
}
func captureInstalledStartup(ctx context.Context, s installedEntrySources) (installedLaunchInput, error) {
	var out installedLaunchInput
	if ctx == nil || s.Executable == nil || s.Home == nil || s.Environment == nil || s.UID == nil || s.Config == nil {
		return out, errors.New("installed entry requires trusted lifetime and readonly capture sources")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	exe, err := s.Executable()
	if err != nil {
		return out, fmt.Errorf("capture installed executable: %w", err)
	}
	home, err := s.Home()
	if err != nil {
		return out, fmt.Errorf("capture installed HOME: %w", err)
	}
	if !filepath.IsAbs(exe) || !filepath.IsAbs(home) {
		return out, errors.New("installed executable and HOME must be captured absolute paths")
	}
	environment := append([]string(nil), s.Environment()...)
	values := make(map[string]string, len(environment))
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if _, exists := values[key]; ok && !exists {
			values[key] = value
		}
	}
	lookup := func(key string) (string, bool) { value, ok := values[key]; return value, ok }
	uid := s.UID()
	if uid < 0 || uint64(uid) > uint64(^uint32(0)) {
		return out, errors.New("invalid captured installed UID")
	}
	captured := s.Config(home, lookup)
	if err = ctx.Err(); err != nil {
		return out, err
	}
	fixtureLabel, _ := lookup("OTTO_FIXTURE_LAUNCHD_LABEL")
	noLaunchctlVal, _ := lookup("OTTO_FIXTURE_NO_LAUNCHCTL")
	return installedLaunchInput{Executable: exe, Home: home, UID: uint32(uid), Config: captured, FixtureLabel: fixtureLabel, NoLaunchctl: noLaunchctlVal == "1"}, nil
}

// Always load the actual bundled manifest. A caller-provided byte field cannot
// bypass fixed-path selection, file validation or the existing bundle verifier.
func prepareInstalledStartup(ctx context.Context, input installedLaunchInput) (*installedLaunchPlan, error) {
	if ctx == nil {
		return nil, errors.New("installed preparation requires lifetime")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(input.Executable) {
		return nil, errors.New("captured absolute installed executable required")
	}
	path := installedBundleManifestPath(input.Executable)
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("read bundled %s: %w", installedBundleManifestName, err)
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("bundled manifest must be a regular file")
	}
	raw, err := io.ReadAll(installedContextReader{ctx: ctx, reader: file})
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(before, after) || !os.SameFile(before, current) || before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		return nil, errors.New("bundled manifest changed while reading")
	}
	input.Manifest = raw
	return prepareInstalledLaunch(ctx, input)
}

// Only a completely verified plan reaches actual constructors/native lifetime.
// No in-process daemon, Ready channel, stored token or credential bootstrap is
// involved. The installed lifecycle drains before native teardown and leaves
// the persistent daemon alive; this fallback also closes early failures.
func runPreparedInstalled(ctx context.Context, plan *installedLaunchPlan) error {
	if ctx == nil || plan == nil || plan.Bundle == nil || plan.HostOptions.Bundle != plan.Bundle || plan.HostOptions.Peer == nil || plan.Assets == nil || !filepath.IsAbs(plan.StateDir) {
		return errors.New("installed run requires its complete verified bundle and paired peer plan")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	shell, err := app.NewInstalledNativeShell()
	if err != nil {
		return err
	}
	shell, err = installedQualification(plan, shell)
	if err != nil {
		return err
	}
	host, err := supervisor.NewHost(ctx, plan.HostOptions)
	if err != nil {
		return err
	}
	peer, ok := host.PeerDeployment()
	if !ok {
		return errors.Join(errors.New("installed supervisor lost captured peer plan"), host.Close(context.Background()))
	}
	runErr := app.RunInstalled(ctx, app.InstalledOptions{Version: plan.HostOptions.AppVersion, Supervisor: host, Shell: shell, Assets: plan.Assets, StateDir: plan.StateDir, WindowStateDataDir: plan.WindowStateDataDir, Peer: &peer, NativeTelemetry: true})
	return errors.Join(runErr, host.Close(context.Background()))
}
func runInstalledWithSources(ctx context.Context, stdout, stderr io.Writer, sources installedEntrySources) int {
	fail := func(err error) int {
		if stderr != nil {
			fmt.Fprintf(stderr, "otto-desktop: %s\n", formatInstalledStartupFailure(err))
		}
		return 1
	}
	if stdout == nil || stderr == nil {
		return fail(errors.New("installed entry requires output writers"))
	}
	input, err := captureInstalledStartup(ctx, sources)
	if err != nil {
		return fail(err)
	}
	plan, err := prepareInstalledStartup(ctx, input)
	if err != nil {
		return fail(err)
	}
	if err = runPreparedInstalled(ctx, plan); err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return 0
		}
		return fail(err)
	}
	return 0
}

// Root main dispatches noargs here; the existing explicit development run stays
// unchanged. This file remains off graph until that reviewed root switch.
func runInstalled(ctx context.Context, stdout, stderr io.Writer) int {
	return runInstalledWithSources(ctx, stdout, stderr, installedEntrySources{Executable: os.Executable, Home: installedHome, Environment: os.Environ, UID: os.Getuid, Config: config.LoadCaptured})
}

// formatInstalledStartupFailure keeps fail-closed startup diagnostics actionable
// without interpolating environment variables, tokens, or touching LaunchAgents.
func formatInstalledStartupFailure(err error) string {
	if err == nil {
		return "installed startup failed (reinstall Otto.app or verify its bundle contents)"
	}
	msg := err.Error()
	for _, marker := range []string{
		"artifact content hash changed",
		"daemon/helper/UI index artifact missing",
		"unrecognized generation file",
		"invalid generation receipt",
		"recorded installed UI index is missing",
		"bundled ottod not found",
	} {
		if strings.Contains(msg, marker) {
			return msg + " (recovery: reinstall Otto.app; no LaunchAgent or profile data was modified)"
		}
	}
	return msg
}
