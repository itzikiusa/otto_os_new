//go:build otto_desktop_probe || otto_inproc_desktop

package main

import (
	"context"
	"fmt"
	"io"
	"otto/internal/config"
	"otto/internal/daemon"
	"otto/internal/desktop/app"
	"otto/internal/hostguard"
	"otto/internal/spa"
	"path/filepath"
)

// Explicit diagnostic mode retains original in-process provider/probe fixtures.
func runDevelopmentShell(ctx context.Context, o developmentOptions, assets spa.AssetLoader, stderr io.Writer) error {
	shell, err := app.NewNativeShell()
	if err != nil {
		return err
	}
	// This diagnostic Wails executable has no pty-holder dispatch. Only an
	// explicitly selected finished ottod may provide durable PTYs here; the
	// default diagnostic fixture remains in-process and never re-execs Wails.
	var holders daemon.SessionHolderFactory
	if o.DaemonPath != "" {
		holders = daemon.SessionHoldersForExecutable(o.DaemonPath)
	}
	server, err := daemon.NewWithOptions(config.Config{DataDir: o.DataDir, LogDir: o.LogDir, Host: "127.0.0.1", Port: o.Port}, daemon.BootOptions{SessionHolders: holders, StartPlugins: true, NativeTelemetry: true, Backup: desktopBackupAdapters(o.DataDir), Kubernetes: desktopKubernetesAdapters(o.DataDir), Usage: desktopUsageAdapters(o.DataDir), Assets: assets, UIAssetDir: o.UIAssetDir, SQLWorkerPath: o.SQLWorkerPath, HostOptions: hostguard.Options{AllowWailsNativeOrigin: true}})
	if err != nil {
		return err
	}
	fmt.Fprintln(stderr, "Otto diagnostic desktop: owns this in-process Go daemon until native shell exit")
	return app.Run(ctx, app.Options{Version: desktopBuildVersion(), Daemon: server, Shell: shell, Assets: assets, NativeTelemetry: true, StateDir: filepath.Join(o.DataDir, "desktop")})
}
