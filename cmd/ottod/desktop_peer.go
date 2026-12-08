//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"otto/internal/daemon"
	"otto/internal/desktop/ownedchild"
	"otto/internal/desktop/supervisor"
	"otto/internal/desktopipc"
)

// desktopPeerBootOptions reads the one captured installation descriptor before
// daemon creation. The selected executable is a root-captured current-executable
// fact, not a page argument. Empty environment retains ordinary daemon behavior.
// Association checks selected files; it does not attest mapped pages or signing.
func desktopPeerBootOptions(ctx context.Context, lookup func(string) (string, bool), executable string, uid uint32, base daemon.BootOptions) (daemon.BootOptions, error) {
	if ctx == nil || lookup == nil {
		return base, errors.New("desktop peer preparation requires captured context and environment")
	}
	if err := ctx.Err(); err != nil {
		return base, err
	}
	path, _ := lookup(supervisor.PeerDescriptorEnvironment)
	if path == "" {
		return base, nil
	}
	p, err := supervisor.ReadPeerDeployment(path, uid)
	if err != nil {
		return base, err
	}
	if !filepath.IsAbs(executable) {
		return base, errors.New("absolute captured daemon executable required")
	}
	actual, err := os.Stat(executable)
	if err != nil {
		return base, err
	}
	selected, err := os.Stat(p.Daemon.Path)
	if err != nil {
		return base, err
	}
	if !os.SameFile(actual, selected) {
		return base, errors.New("running daemon is not the selected installed executable")
	}
	if err = ctx.Err(); err != nil {
		return base, err
	}
	holders, err := capturedSessionHolders(ctx, executable, ownedchild.Artifact{Path: p.PTYHolder.Path, SHA256: p.PTYHolder.SHA256})
	if err != nil {
		return base, err
	}
	base.SessionHolders = holders
	base.DesktopPeer = &daemon.DesktopPeerOptions{SocketPath: p.SocketPath, TrustedExecutable: desktopipc.Artifact{Path: p.Desktop.Path, SHA256: p.Desktop.SHA256}}
	base.NativeTelemetry = true
	base.HostOptions.AllowWailsNativeOrigin = p.AllowWailsNativeOrigin
	return base, nil
}
