//go:build !otto_desktop_probe && !otto_inproc_desktop

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"otto/internal/desktop/app"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/reservedendpoint"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"otto/internal/spa"
	"path/filepath"
	"strconv"
	"strings"
)

// absoluteRaw prefixes relative selectors without lexical Clean: explicit
// symlink/.. profile semantics remain the OS's, as in the existing entrypoint.
func absoluteRaw(path string) (string, error) {
	if filepath.IsAbs(path) {
		return path, nil
	}
	cwd, e := os.Getwd()
	if e != nil {
		return "", e
	}
	return cwd + string(os.PathSeparator) + path, nil
}
func runDevelopmentShell(ctx context.Context, o developmentOptions, assets spa.AssetLoader, stderr io.Writer) error {
	if err := validateOwnedQualification(o); err != nil {
		return err
	}
	shell, e := app.NewOwnedNativeShell()
	if e != nil {
		return e
	}
	self, e := os.Executable()
	if e != nil {
		return e
	}
	if o.DaemonPath == "" {
		o.DaemonPath = filepath.Join(filepath.Dir(self), "ottod")
	}
	if o.SQLWorkerPath == "" {
		o.SQLWorkerPath = filepath.Join(filepath.Dir(self), "otto-sql-ast")
	}
	desktop, e := ownedchild.CaptureArtifact(ctx, self)
	if e != nil {
		return e
	}
	daemon, e := ownedchild.CaptureArtifact(ctx, o.DaemonPath)
	if e != nil {
		return e
	}
	data, e := absoluteRaw(o.DataDir)
	if e != nil {
		return e
	}
	logs, e := absoluteRaw(o.LogDir)
	if e != nil {
		return e
	}
	ui, e := absoluteRaw(o.UIAssetDir)
	if e != nil {
		return e
	}
	// Only this freshly created private directory is removed, after Run has joined
	// the original child. Failed join cannot reach the deferred removal.
	peerDir, e := ownedchild.NewPeerDirectory()
	if e != nil {
		return e
	}
	cleanupSafe := true // No child has been acquired yet.
	defer func() {
		if cleanupSafe {
			_ = os.RemoveAll(peerDir)
		}
	}()
	// Keep this original reserved socket across exec/daemon boot; explicit :0
	// chooses once and the actual selected port is sent through the control FD.
	endpoint, e := reservedendpoint.Reserve(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(int(o.Port))))
	if e != nil {
		return e
	}
	defer func() {
		// A panic/unproved child join must retain original authority, just like
		// the private peer directory. Normal Run joins child and peer borrowers.
		if cleanupSafe {
			_ = endpoint.Close()
		}
	}()
	_, selectedPort, e := net.SplitHostPort(strings.TrimPrefix(endpoint.Origin(), "http://"))
	if e != nil {
		return e
	}
	port, e := strconv.ParseUint(selectedPort, 10, 16)
	if e != nil || port == 0 {
		return errors.New("reserved desktop endpoint has no concrete port")
	}
	transfer, e := endpoint.Duplicate()
	if e != nil {
		return e
	}
	defer transfer.Close() // Covers cancellation before Launcher.Start takes it.
	request := ownedchild.Start{Version: 1, DataDir: data, LogDir: logs, UIAssetDir: ui, SQLWorkerPath: o.SQLWorkerPath, Port: uint32(port), Desktop: desktop, Daemon: daemon, SocketPath: peerDir + string(os.PathSeparator) + "host.sock"}
	launcher, e := ownedchild.NewLauncherWithListener(request, os.Environ(), os.Stdout, stderr, transfer)
	if e != nil {
		return e
	}
	fmt.Fprintln(stderr, "Otto development desktop: owns the selected external Go daemon until native shell exit")
	// A panic or an unjoined Run must preserve the peer directory. A normal
	// Run return proves that the original child joined its sole Wait.
	cleanupSafe = false
	e = ownedchild.Run(ctx, request, launcher.Start, func(owner context.Context, ready ownedchild.Ready) error {
		inspector, e := processidentity.NewInspector()
		if e != nil {
			return e
		}
		pid := launcher.ProcessID()
		if pid <= 0 {
			return errors.New("original daemon process handle unavailable")
		}
		expected, e := inspector.InspectBasic(owner, processidentity.PID(pid))
		if e != nil {
			return e
		}
		if expected == nil || expected.Zombie || expected.RealUID == nil || expected.Executable == nil {
			return errors.New("original daemon incarnation unavailable")
		}
		handler, e := spa.NewNativeWithFirstPartyPlugins(assets, "http://"+ready.Address, spa.ResolveFirstPartyPluginDir(os.LookupEnv, data))
		if e != nil {
			return e
		}
		peer := supervisor.PeerDeployment{Desktop: supervisor.PeerArtifact{Path: desktop.Path, SHA256: desktop.SHA256}, Daemon: supervisor.PeerArtifact{Path: daemon.Path, SHA256: daemon.SHA256}, SocketPath: request.SocketPath, AllowWailsNativeOrigin: true}
		return shell.RunOwned(owner, app.OwnedBoot{Version: desktopBuildVersion(), APIOrigin: "http://" + ready.Address, AssetHandler: handler, StateDir: filepath.Join(o.DataDir, "desktop"), Peer: peer, ExpectedDaemon: *expected, DaemonLifetime: ownedchild.FromContext(owner)})
	})
	cleanupSafe = true
	return ownedDevelopmentResult(e)
}
