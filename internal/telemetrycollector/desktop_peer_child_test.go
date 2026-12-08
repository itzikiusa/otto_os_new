//go:build darwin

package telemetrycollector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	usageSampler "otto/internal/usage/sampler"
	"path/filepath"
	"testing"
	"time"
)

// Coordinator opt-in only: use the already finished desktopipc fixture helper,
// not a desktop, provider or production daemon. Normal tests never exec a child.
func TestRootOwnedExternalDesktopPeerResources(t *testing.T) {
	if os.Getenv("OTTO_COLLECTOR_PEER_CHILD_PROBE") != "1" {
		t.Skip("requires coordinator-selected finished private child artifact; skip is not resource proof")
	}
	path, hash := os.Getenv("OTTO_COLLECTOR_PEER_CHILD_EXECUTABLE"), os.Getenv("OTTO_COLLECTOR_PEER_CHILD_SHA256")
	if !filepath.IsAbs(path) || hash == "" {
		t.Fatal("explicit finished helper and recorded SHA256 are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "otto-pr-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	home, tmp := filepath.Join(dir, "home"), filepath.Join(dir, "tmp")
	for _, p := range []string{home, tmp} {
		if err = os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	socket := filepath.Join(dir, "owner", "host.sock")
	mode := desktopipc.TransportOnly
	requireAdmission := os.Getenv("OTTO_COLLECTOR_PEER_REQUIRE_ADMISSION") == "1"
	if requireAdmission {
		mode = desktopipc.CollectorAdmission
	}
	server, err := desktopipc.Listen(ctx, desktopipc.Options{Mode: mode, SocketPath: socket, OwnerUID: uint32(os.Getuid()), TrustedExecutable: desktopipc.Artifact{Path: path, SHA256: hash}, Inspector: inspector})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close(context.Background())
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(current)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, readErr := io.Copy(h, file)
	if err = errors.Join(readErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	childCtx, kill := context.WithCancel(ctx)
	defer kill()
	cmd := exec.CommandContext(childCtx, path, "-test.run=^TestDesktopIPCChildHelper$", "-test.count=1")
	cmd.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "OTTO_DESKTOPIPC_CHILD_HELPER=1", "OTTO_DESKTOPIPC_SOCKET=" + socket, "OTTO_DESKTOPIPC_SERVER_EXECUTABLE=" + current, "OTTO_DESKTOPIPC_SERVER_SHA256=" + hex.EncodeToString(h.Sum(nil))}
	if requireAdmission {
		cmd.Env = append(cmd.Env, "OTTO_DESKTOPIPC_REQUIRE_REGISTRATION=1")
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait(); close(waited) }()
	defer func() { kill(); <-waited }()
	var peer *desktopipc.VerifiedPeer
	var pending *desktopipc.PendingPeer
	if requireAdmission {
		pending, err = server.AcceptPending(ctx)
		if err == nil {
			peer = pending.Peer()
		}
	} else {
		peer, err = server.Accept(ctx)
	}
	if err != nil {
		t.Fatal(err)
	}
	lease, err := peer.Acquire(ctx, inspector)
	if err != nil {
		t.Fatal(err)
	}
	id := lease.Identity()
	lease.Release()
	if id.PID != processidentity.PID(cmd.Process.Pid) || id.PID == processidentity.PID(os.Getpid()) {
		t.Fatal("not selected different child kernel identity")
	}
	raw, err := usageSampler.NewProcessResources(inspector)
	if err != nil {
		t.Fatal(err)
	}
	s := coreService(t)
	s.sampler = newResourceSampler(raw)
	s.sampler.identity = inspector
	s.hostMode = HostModeNativePending
	var r *DesktopRegistration
	if requireAdmission {
		r, err = s.AdmitDesktopPeer(ctx, pending)
	} else {
		r, err = s.RegisterDesktopPeer(ctx, peer)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	if requireAdmission && !pending.ShutdownComplete() {
		t.Fatal("actual registration admission handshake did not join")
	}
	owned, release, err := r.beginSample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := r.discover(owned)
	if err != nil {
		release()
		t.Fatal(err)
	}
	found := false
	for _, target := range targets {
		if target.label == "desktop" && sameDesktopIdentity(target.identity, id) {
			found = true
		}
	}
	if !found || len(targets) > 16 {
		release()
		t.Fatal("real external desktop target/sourcecap absent", len(targets))
	}
	points, err := s.sampler.sampleTargetsWithDesktopContext(ctx, targets, time.Now(), owned)
	if err != nil {
		release()
		t.Fatal(err)
	}
	measured := false
	for _, point := range points {
		if point.Process == "desktop" && point.RSSMB != nil && *point.RSSMB > 0 {
			measured = true
		}
	}
	if !measured {
		release()
		t.Fatal("actual distinct child desktop RSS was not measured")
	}
	release()
	// The ordinary worker must publish desktop as distinct from its own daemon.
	s.config.Enabled = true
	if err = s.sampleResources(ctx); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	daemon, desktop := false, false
	for _, point := range s.points.points {
		daemon = daemon || point.Process == "daemon"
		desktop = desktop || point.Process == "desktop"
	}
	s.mu.Unlock()
	if !daemon || !desktop {
		t.Fatal("distinct actual daemon/desktop aggregation missing")
	}
	kill()
	select {
	case <-waited:
	case <-ctx.Done():
		t.Fatal("owned child was not reaped")
	}
	select {
	case <-peer.Done():
	case <-ctx.Done():
		t.Fatal("child exit did not revoke peer")
	}
	if err = r.Close(ctx); err != nil || !r.ShutdownComplete() {
		t.Fatal("resource registration did not join", err)
	}
	if err = peer.Close(ctx); err != nil || !peer.ShutdownComplete() {
		t.Fatal("resource lease/peer did not join", err)
	}
}
