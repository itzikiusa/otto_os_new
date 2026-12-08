//go:build darwin

package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/desktopipc"
	"otto/internal/telemetrycollector"
	"path/filepath"
	"testing"
	"time"
)

// Root-only actual different-process driver for the daemon listener actor. The
// normal suite skips it; no worker native/provider/installed process is invoked.
func TestRootOwnedDaemonDesktopPeerRuntime(t *testing.T) {
	if os.Getenv("OTTO_DAEMON_DESKTOP_PEER_CHILD_PROBE") != "1" {
		t.Skip("requires coordinator-selected finished REG-mode fixture; skip is not actor process proof")
	}
	executable, hash := os.Getenv("OTTO_DAEMON_DESKTOP_PEER_CHILD_EXECUTABLE"), os.Getenv("OTTO_DAEMON_DESKTOP_PEER_CHILD_SHA256")
	if !filepath.IsAbs(executable) || hash == "" {
		t.Fatal("explicit finished admission helper artifact and recorded SHA256 are required")
	}
	f := newDesktopRuntimeFixture(t, telemetrycollector.HostModeNativePending)
	f.options.TrustedExecutable = desktopipc.Artifact{Path: executable, SHA256: hash}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	owner, err := newDesktopPeerRuntime(ctx, f.telemetry, f.options)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(context.Background())
	if err = owner.Start(ctx); err != nil {
		t.Fatal(err)
	}
	parent, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(parent)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, file)
	if err = errors.Join(readErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	home, tmp := filepath.Join(f.root, "child-home"), filepath.Join(f.root, "child-tmp")
	for _, dir := range []string{home, tmp} {
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	childCtx, kill := context.WithCancel(ctx)
	defer kill()
	cmd := exec.CommandContext(childCtx, executable, "-test.run=^TestDesktopIPCChildHelper$", "-test.count=1")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "OTTO_DESKTOPIPC_CHILD_HELPER=1", "OTTO_DESKTOPIPC_REQUIRE_REGISTRATION=1", "OTTO_DESKTOPIPC_SOCKET=" + f.options.SocketPath, "OTTO_DESKTOPIPC_SERVER_EXECUTABLE=" + parent, "OTTO_DESKTOPIPC_SERVER_SHA256=" + hex.EncodeToString(h.Sum(nil))}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait(); close(waited) }()
	defer func() { kill(); <-waited }()
	waitDesktopActive(t, owner, true)
	owner.mu.Lock()
	actualRegistration, peer := owner.registration, owner.peer
	owner.mu.Unlock()
	if actualRegistration == nil || peer == nil {
		t.Fatal("actor published no concrete actual registration/peer")
	}
	lease, err := peer.Acquire(ctx, f.telemetry.inspector)
	if err != nil {
		t.Fatal(err)
	}
	id := lease.Identity()
	lease.Release()
	if int(id.PID) != cmd.Process.Pid || int(id.PID) == os.Getpid() {
		t.Fatal("actor did not authenticate selected different child")
	}
	if err = owner.Close(context.Background()); err != nil || !owner.ShutdownComplete() || !actualRegistration.ShutdownComplete() || !peer.ShutdownComplete() {
		t.Fatal("actor/registration/peer did not join", err)
	}
	// Source peer exit follows EOF normally. Do not kill the helper on success.
	select {
	case err = <-waited:
		if err != nil {
			t.Fatal("actual helper failed instead of observing REG lifetime EOF", err)
		}
	case <-ctx.Done():
		t.Fatal("owned child was not reaped after listener close")
	}
	if _, ok := f.telemetry.service.DesktopPeerBinding(f.telemetry.inspector); !ok {
		t.Fatal("actor closure stopped borrowed telemetry")
	}
}
