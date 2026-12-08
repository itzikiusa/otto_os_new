//go:build !otto_desktop_probe && !otto_inproc_desktop

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"otto/internal/adoption"
	"otto/internal/desktop/app"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/profilestore"
	"otto/internal/desktop/reservedendpoint"
	"otto/internal/spa"
	"path/filepath"
	"strconv"
)

// Selection is explicit, pinned and Go-owned. It is resolved BEFORE normal
// daemon/supervisor composition, and never inferred from a live user profile.
func runSelectedDevelopmentShell(ctx context.Context, o developmentOptions, assets spa.AssetLoader, stderr io.Writer) (result error) {
	if ctx == nil {
		return errors.New("selected prepared startup requires owning context")
	}
	prepared, err := adoption.LoadPrepared(ctx, o.SelectedPreparedDir, o.SelectedPreparedSHA)
	if err != nil {
		return fmt.Errorf("selected prepared: %w", err)
	}
	selection, err := prepared.ContinuitySelection()
	if err != nil {
		return fmt.Errorf("selected prepared: %w", err)
	}
	selectedData, err := absoluteRaw(o.DataDir)
	if err != nil {
		return err
	}
	canonicalData, err := filepath.EvalSymlinks(selectedData)
	if err != nil {
		return err
	}
	if canonicalData != prepared.ProfileDirectory() {
		return errors.New("selected prepared requires explicit data-dir naming its copied target profile")
	}
	phase, err := prepared.Journal().Status(ctx, selection.Generation, selection.EnvelopeSHA256, selection.TypedPlanSHA256)
	if err != nil {
		return err
	}
	if phase != "pending" && phase != "data_ready" && phase != "committed" {
		return errors.New("selected prepared generation requires Recovery")
	}
	pinnedOrigin, err := url.Parse(selection.TargetAPIOrigin)
	if err != nil || pinnedOrigin.Scheme != "http" || pinnedOrigin.Hostname() != "127.0.0.1" || pinnedOrigin.User != nil || pinnedOrigin.Path != "" || pinnedOrigin.RawQuery != "" || pinnedOrigin.Fragment != "" {
		return errors.New("selected prepared target origin is not an exact loopback HTTP endpoint")
	}
	pinnedPort, err := strconv.ParseUint(pinnedOrigin.Port(), 10, 16)
	if err != nil || pinnedPort == 0 {
		return errors.New("selected prepared target port is invalid")
	}
	port := uint64(o.Port)
	if port == 0 {
		port = pinnedPort
	}
	endpoint, err := reservedendpoint.Reserve(ctx, net.JoinHostPort("127.0.0.1", strconv.FormatUint(port, 10)))
	if err != nil {
		return err
	}
	transferred := false
	defer func() {
		if !transferred {
			result = errors.Join(result, endpoint.Close())
		}
	}()
	if phase != "committed" && endpoint.Origin() != selection.TargetAPIOrigin {
		return errors.New("selected prepared first activation requires its pinned target port")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if o.DaemonPath == "" {
		o.DaemonPath = filepath.Join(filepath.Dir(self), "ottod")
	}
	if o.SQLWorkerPath == "" {
		o.SQLWorkerPath = filepath.Join(filepath.Dir(self), "otto-sql-ast")
	}
	desktop, err := ownedchild.CaptureArtifact(ctx, self)
	if err != nil {
		return err
	}
	daemon, err := ownedchild.CaptureArtifact(ctx, o.DaemonPath)
	if err != nil {
		return err
	}
	logs, err := absoluteRaw(o.LogDir)
	if err != nil {
		return err
	}
	ui, err := absoluteRaw(o.UIAssetDir)
	if err != nil {
		return err
	}
	peerDir, err := ownedchild.NewPeerDirectory()
	if err != nil {
		return err
	}
	cleanupSafe := true
	defer func() {
		if cleanupSafe {
			result = errors.Join(result, os.RemoveAll(peerDir))
		}
	}()
	var captured *adoption.CapturedOwner
	if phase != "committed" {
		captured, err = prepared.AcquireCapturedOwner(ctx)
		if err != nil {
			return err
		}
		defer func() { result = errors.Join(result, captured.Close()) }()
	}
	profile, err := profilestore.Open(prepared.ProfileDirectory())
	if err != nil {
		return err
	}
	defer func() {
		if !transferred {
			result = errors.Join(result, profile.Close())
		}
	}()
	shell, err := app.NewSelectedOwnedNativeShell()
	if err != nil {
		return err
	}
	request := ownedchild.Start{Version: 1, DataDir: prepared.ProfileDirectory(), LogDir: logs, UIAssetDir: ui, SQLWorkerPath: o.SQLWorkerPath, Port: uint32(port), Desktop: desktop, Daemon: daemon, SocketPath: filepath.Join(peerDir, "host.sock")}
	fmt.Fprintln(stderr, "Otto selected desktop: owns an independent copied profile and its original Go daemon")
	// RunSelected now owns profile/listener cleanup. Its outer shared lease owns
	// every original child/native borrower; an unproved return retains resources.
	transferred = true
	cleanupSafe = false
	result = shell.RunSelected(ctx, app.SelectedOwnedBoot{Version: desktopBuildVersion(), Prepared: prepared, Profile: profile, CapturedOwner: captured, Endpoint: endpoint, Request: request, Assets: assets, StateDir: filepath.Join(prepared.ProfileDirectory(), "desktop"), Environment: os.Environ(), Stdout: os.Stdout, Stderr: stderr})
	cleanupSafe = result == nil
	return result
}
