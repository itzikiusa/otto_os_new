//go:build darwin || linux

package desktopipc

// Coordinator-only different-process proof. Normal component tests skip both
// entry points; the author does not execute this child/native opt-in fixture.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/processidentity"
	"path/filepath"
	"testing"
	"time"
)

func TestDesktopIPCChildHelper(t *testing.T) {
	if os.Getenv("OTTO_DESKTOPIPC_CHILD_HELPER") != "1" {
		t.Skip("coordinator-owned child entry point; no normal process execution")
	}
	socket, server, hash := os.Getenv("OTTO_DESKTOPIPC_SOCKET"), os.Getenv("OTTO_DESKTOPIPC_SERVER_EXECUTABLE"), os.Getenv("OTTO_DESKTOPIPC_SERVER_SHA256")
	if !filepath.IsAbs(socket) || !filepath.IsAbs(server) || hash == "" {
		t.Fatal("explicit private child authority is required")
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	connect := Connect
	if os.Getenv("OTTO_DESKTOPIPC_REQUIRE_REGISTRATION") == "1" {
		connect = ConnectRegistered
	}
	client, err := connect(ctx, ClientOptions{SocketPath: socket, OwnerUID: uint32(os.Getuid()), TrustedExecutable: Artifact{Path: server, SHA256: hash}, Inspector: inspector})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(context.Background())
	select {
	case <-client.Done():
	case <-ctx.Done():
		t.Fatal("owned child did not observe endpoint close")
	}
}
func TestRootOwnedKernelPeerChild(t *testing.T) {
	if os.Getenv("OTTO_DESKTOPIPC_CHILD_PROBE") != "1" {
		t.Skip("requires explicit coordinator opt-in; skipped is not child proof")
	}
	path, hash := os.Getenv("OTTO_DESKTOPIPC_CHILD_EXECUTABLE"), os.Getenv("OTTO_DESKTOPIPC_CHILD_SHA256")
	if !filepath.IsAbs(path) || hash == "" {
		t.Fatal("explicit finished fixture executable and recorded SHA256 are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	selected, err := openTrusted(ctx, Artifact{Path: path, SHA256: hash})
	if err != nil {
		t.Fatal(err)
	}
	_ = selected.file.Close()
	f := setup(t)
	opts := f.options()
	opts.SocketPath = filepath.Join(f.dir, "child", "host.sock")
	opts.TrustedExecutable = Artifact{Path: path, SHA256: hash}
	server, err := Listen(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close(context.Background())
	home := filepath.Join(f.dir, "private-home")
	tmp := filepath.Join(f.dir, "private-tmp")
	for _, dir := range []string{home, tmp} {
		if err = os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	currentFile, err := os.Open(current)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, currentFile)
	closeErr := currentFile.Close()
	if err = errors.Join(readErr, closeErr); err != nil {
		t.Fatal(err)
	}
	childCtx, killChild := context.WithCancel(ctx)
	defer killChild()
	cmd := exec.CommandContext(childCtx, path, "-test.run=^TestDesktopIPCChildHelper$", "-test.count=1")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "OTTO_DESKTOPIPC_CHILD_HELPER=1", "OTTO_DESKTOPIPC_SOCKET=" + opts.SocketPath, "OTTO_DESKTOPIPC_SERVER_EXECUTABLE=" + current, "OTTO_DESKTOPIPC_SERVER_SHA256=" + hex.EncodeToString(h.Sum(nil))}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait(); close(waited) }()
	defer func() { killChild(); <-waited }()
	peer, err := server.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := peer.Acquire(ctx, f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	id := lease.Identity()
	if id.PID != processidentity.PID(cmd.Process.Pid) || id.PID == processidentity.PID(os.Getpid()) || id.RealUID == nil || *id.RealUID != uint32(os.Getuid()) {
		t.Fatal("different real child kernel identity not established")
	}
	killChild()
	select {
	case <-waited:
	case <-ctx.Done():
		t.Fatal("owned child was not reaped")
	}
	select {
	case <-peer.Done():
	case <-ctx.Done():
		t.Fatal("child exit did not revoke actual connection")
	}
	if peer.ShutdownComplete() {
		t.Fatal("held sampling lease was not joined separately")
	}
	lease.Release()
	if err = peer.Close(ctx); err != nil || !peer.ShutdownComplete() {
		t.Fatal(err)
	}
	if err = server.Close(ctx); err != nil || !server.ShutdownComplete() {
		t.Fatal(err)
	}
}
