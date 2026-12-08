//go:build darwin || linux

package desktopipc

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"otto/internal/processidentity"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type ipcFixture struct {
	dir, path string
	artifact  Artifact
	inspector *processidentity.Inspector
	s         *Server
}

func setup(t *testing.T) *ipcFixture {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "otto-di-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, err = io.Copy(h, file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	f := &ipcFixture{dir: dir, path: filepath.Join(dir, "owner", "host.sock"), artifact: Artifact{Path: exe, SHA256: hex.EncodeToString(h.Sum(nil))}, inspector: inspector}
	f.s, err = Listen(context.Background(), f.options())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.s.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return f
}
func (f *ipcFixture) options() Options {
	return Options{SocketPath: f.path, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.artifact, Inspector: f.inspector}
}
func (f *ipcFixture) client(ctx context.Context) (*Client, error) {
	return Connect(ctx, ClientOptions{SocketPath: f.path, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.artifact, Inspector: f.inspector})
}
func (f *ipcFixture) pair(t *testing.T) (*Client, *VerifiedPeer) {
	t.Helper()
	type accepted struct {
		p   *VerifiedPeer
		err error
	}
	ch := make(chan accepted, 1)
	go func() { p, err := f.s.Accept(context.Background()); ch <- accepted{p, err} }()
	client, err := f.client(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a := <-ch
	if a.err != nil || a.p == nil {
		t.Fatal(a.err)
	}
	t.Cleanup(func() { _ = client.Close(context.Background()) })
	return client, a.p
}
func TestKernelPeerIdentityAndOpaqueLease(t *testing.T) {
	f := setup(t)
	client, peer := f.pair(t)
	defer client.Close(context.Background())
	lease, err := peer.Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	id := lease.Identity()
	if id.PID != processidentity.PID(os.Getpid()) || id.RealUID == nil || *id.RealUID != uint32(os.Getuid()) || id.Executable == nil {
		t.Fatal("kernel/self inspector identity was not retained")
	}
	lease.Release()
	lease.Release()
	if _, err = json.Marshal(peer); err == nil {
		t.Fatal("opaque peer serialized")
	}
	if _, err = json.Marshal(lease); err == nil {
		t.Fatal("opaque lease serialized")
	}
	other, _ := processidentity.NewInspector()
	if _, err = peer.Acquire(context.Background(), other); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("foreign Inspector authority accepted", err)
	}
}
func TestEOFFencesAndJoinsOutstandingLease(t *testing.T) {
	f := setup(t)
	client, peer := f.pair(t)
	lease, err := peer.Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.Done():
	case <-time.After(time.Second):
		t.Fatal("EOF did not revoke")
	}
	if _, err = peer.Acquire(context.Background(), f.inspector); err == nil {
		t.Fatal("revoked peer admitted sampling")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err = peer.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("peer close ignored held work", err)
	}
	lease.Release()
	if err = peer.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err = f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(f.path); !os.IsNotExist(err) {
		t.Fatal("owned socket not removed", err)
	}
}
func TestServerCloseCancelsAcceptAndPreservesOwnershipUntilJoin(t *testing.T) {
	f := setup(t)
	done := make(chan error, 1)
	go func() { _, err := f.s.Accept(context.Background()); done <- err }()
	if err := f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("closed accept succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("accept did not join")
	}
	if _, err := f.s.Accept(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}
func TestClientAndServerRequireSelectedExecutableBytes(t *testing.T) {
	f := setup(t)
	bad := f.artifact
	bad.SHA256 = strings.Repeat("0", 64)
	opts := f.options()
	opts.SocketPath = filepath.Join(f.dir, "bad", "host.sock")
	opts.TrustedExecutable = bad
	if s, err := Listen(context.Background(), opts); err == nil {
		_ = s.Close(context.Background())
		t.Fatal("wrong selected bytes accepted")
	}
	done := make(chan error, 1)
	go func() { _, err := f.s.Accept(context.Background()); done <- err }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	client, err := Connect(ctx, ClientOptions{SocketPath: f.path, OwnerUID: uint32(os.Getuid()), TrustedExecutable: bad, Inspector: f.inspector})
	if err == nil {
		_ = client.Close(context.Background())
		t.Fatal("client trusted wrong server artifact")
	}
	_ = f.s.Close(context.Background())
	<-done
}
func TestPrivateEndpointRefusesUnownedPathsWithoutMutation(t *testing.T) {
	f := setup(t)
	opts := f.options()
	opts.SocketPath = filepath.Join(f.dir, "open", "host.sock")
	if err := os.Mkdir(filepath.Dir(opts.SocketPath), 0755); err != nil {
		t.Fatal(err)
	}
	// Deliberately public fixture permissions must survive a restrictive umask.
	if err := os.Chmod(filepath.Dir(opts.SocketPath), 0755); err != nil {
		t.Fatal(err)
	}
	if s, err := Listen(context.Background(), opts); err == nil {
		_ = s.Close(context.Background())
		t.Fatal("public directory accepted")
	}
	st, _ := os.Stat(filepath.Dir(opts.SocketPath))
	if st.Mode().Perm() != 0755 {
		t.Fatal("changed preexisting directory permissions")
	}
	opts.SocketPath = filepath.Join(f.dir, "collision", "host.sock")
	if err := os.Mkdir(filepath.Dir(opts.SocketPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.SocketPath, []byte("preserve unrelated file"), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := Listen(context.Background(), opts); err == nil {
		_ = s.Close(context.Background())
		t.Fatal("overwrote regular file")
	}
	b, _ := os.ReadFile(opts.SocketPath)
	if string(b) != "preserve unrelated file" {
		t.Fatal("damaged unrelated file")
	}
	if s, err := Listen(context.Background(), f.options()); err == nil {
		_ = s.Close(context.Background())
		t.Fatal("second listener stole active owner")
	}
}
func TestProtocolVersionChallengeBoundsAndNoPIDPayload(t *testing.T) {
	for _, kind := range []string{"version", "challenge", "magic", "truncated", "json-pid"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t)
			done := make(chan error, 1)
			go func() {
				p, err := f.s.Accept(context.Background())
				if p != nil {
					_ = p.Close(context.Background())
				}
				done <- err
			}()
			conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: f.path, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			frame := make([]byte, 42)
			if _, err = io.ReadFull(conn, frame); err != nil {
				t.Fatal(err)
			}
			if string(frame[:8]) != "OTTO-IPC" || binary.BigEndian.Uint16(frame[8:10]) != 1 {
				t.Fatal("unexpected protocol challenge")
			}
			copy(frame[:8], "OTTO-HST")
			switch kind {
			case "version":
				binary.BigEndian.PutUint16(frame[8:10], 2)
			case "challenge":
				frame[10] ^= 1
			case "magic":
				copy(frame[:8], "BADMAGIC")
			case "truncated":
				frame = frame[:12]
			case "json-pid":
				frame = []byte(`{"pid":1,"receipt":{}}`)
			}
			_, _ = conn.Write(frame)
			_ = conn.CloseWrite()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("invalid control frame granted peer")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("bad handshake did not terminate")
			}
		})
	}
}
func TestHandshakeCancellationBothDirections(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := f.s.Accept(ctx); done <- err }()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: f.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	frame := make([]byte, 42)
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err = io.ReadFull(conn, frame); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled handshake did not join")
	}
}
func TestPeerCloseAndZeroValuesCannotIssue(t *testing.T) {
	var p VerifiedPeer
	if _, err := p.Acquire(context.Background(), nil); err == nil {
		t.Fatal("zero peer issued capability")
	}
	var lease Lease
	lease.Release()
	f := setup(t)
	client, peer := f.pair(t)
	_ = client.Close(context.Background())
	select {
	case <-peer.Done():
	case <-time.After(time.Second):
		t.Fatal("close did not revoke")
	}
}
func TestConcurrentCloseWaitersJoin(t *testing.T) {
	f := setup(t)
	client, _ := f.pair(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.s.Close(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := client.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOpaqueCapabilityValuesCannotSerialize(t *testing.T) {
	f := setup(t)
	client, peer := f.pair(t)
	defer client.Close(context.Background())
	lease, err := peer.Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if _, err = json.Marshal(*peer); err == nil {
		t.Error("peer value bypassed opaque serializer")
	}
	if _, err = json.Marshal(*lease); err == nil {
		t.Error("lease value bypassed opaque serializer")
	}
}

func TestLeaseValueCopiesReleaseOneAdmission(t *testing.T) {
	f := setup(t)
	client, peer := f.pair(t)
	lease, err := peer.Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	copyOfLease := *lease
	lease.Release()
	copyOfLease.Release()
	_ = client.Close(context.Background())
	if err = peer.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestClientHandshakeCancellationJoinsAgainstSilentTrustedPeer(t *testing.T) {
	f := setup(t)
	path := filepath.Join(f.dir, "silent", "host.sock")
	endpoint, err := listenEndpoint(path, uint32(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		client, err := Connect(ctx, ClientOptions{SocketPath: path, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.artifact, Inspector: f.inspector})
		if client != nil {
			_ = client.Close(context.Background())
		}
		done <- err
	}()
	_ = endpoint.listener.SetDeadline(time.Now().Add(time.Second))
	conn, err := endpoint.listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("client handshake cancellation lost", err)
		}
	case <-time.After(time.Second):
		t.Fatal("client handshake task did not join")
	}
}
func TestChangedArtifactStampAndRestoredMtimeAreRejected(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "native")
	original := []byte("synthetic selected artifact; never executed")
	if err := os.WriteFile(path, original, 0755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(original)
	trusted, err := openTrusted(ctx, Artifact{Path: path, SHA256: hex.EncodeToString(sum[:])})
	if err != nil {
		t.Fatal(err)
	}
	defer trusted.file.Close()
	before, _ := os.Stat(path)
	if err = os.WriteFile(path, original, 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = trusted.unchanged(path); err == nil {
		t.Fatal("restoredmtime bypassed selected file change stamp")
	}
}
func TestSameBytesInUnrelatedExecutablePathDoNotGrantKernelPeer(t *testing.T) {
	f := setup(t)
	source, err := os.Open(f.artifact.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	copyPath := filepath.Join(f.dir, "copy")
	dest, err := os.OpenFile(copyPath, os.O_CREATE|os.O_WRONLY, 0755)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dest, source)
	closeErr := dest.Close()
	if err = errors.Join(copyErr, closeErr); err != nil {
		t.Fatal(err)
	}
	opts := f.options()
	opts.SocketPath = filepath.Join(f.dir, "unrelated", "host.sock")
	opts.TrustedExecutable.Path = copyPath
	s, err := Listen(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	done := make(chan error, 1)
	go func() {
		p, err := s.Accept(context.Background())
		if p != nil {
			_ = p.Close(context.Background())
		}
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	client, err := Connect(ctx, ClientOptions{SocketPath: opts.SocketPath, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.artifact, Inspector: f.inspector})
	if client != nil {
		_ = client.Close(context.Background())
	}
	if err == nil {
		t.Fatal("foreign executable association granted")
	}
	if err = <-done; !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
}

func TestLeaseContextRevokedBeforeItsWorkJoins(t *testing.T) {
	f := setup(t)
	client, peer := f.pair(t)
	lease, err := peer.Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	_ = client.Close(context.Background())
	select {
	case <-lease.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel sampling context")
	}
	if peer.ShutdownComplete() {
		t.Fatal("claimed join before held sampling finished")
	}
	lease.Release()
	if err = peer.Close(context.Background()); err != nil || !peer.ShutdownComplete() {
		t.Fatal(err)
	}
}
func TestCleanupPreservesReplacedSocketAndReportsJoinedDiagnostic(t *testing.T) {
	f := setup(t)
	if err := os.Remove(f.path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.path, []byte("replacement; preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	err := f.s.Close(context.Background())
	if !errors.Is(err, ErrUnauthorized) || !f.s.ShutdownComplete() {
		t.Fatal("cleanup replacement fence/join lost", err)
	}
	content, _ := os.ReadFile(f.path)
	if string(content) != "replacement; preserve" {
		t.Fatal("removed unrelated replacement")
	}
	f.s = nil
}
func TestFailedEndpointConstructionReleasesOwnerLock(t *testing.T) {
	f := setup(t)
	opts := f.options()
	opts.SocketPath = filepath.Join(f.dir, "retry", "host.sock")
	if err := os.Mkdir(filepath.Dir(opts.SocketPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(opts.SocketPath, []byte("private fixture collision"), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := Listen(context.Background(), opts); err == nil {
		_ = s.Close(context.Background())
		t.Fatal("collision accepted")
	}
	if err := os.Remove(opts.SocketPath); err != nil {
		t.Fatal(err)
	}
	s, err := Listen(context.Background(), opts)
	if err != nil {
		t.Fatal("failure leaked lock/endpoint ownership", err)
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestStalePrivateSocketReclaimedUnderNewOwnerLock(t *testing.T) {
	f := setup(t)
	path := filepath.Join(f.dir, "stale", "host.sock")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	opts := f.options()
	opts.SocketPath = path
	s, err := Listen(context.Background(), opts)
	if err != nil {
		t.Fatal("private stale endpoint not reclaimed", err)
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOpaqueCapabilityCannotDeserializePIDOrReceipt(t *testing.T) {
	for _, raw := range []string{`{}`, `{"pid":1}`, `{"receipt":{"pid":1}}`} {
		var peer VerifiedPeer
		if err := json.Unmarshal([]byte(raw), &peer); err == nil {
			t.Error("opaque peer accepted JSON")
		}
		var lease Lease
		if err := json.Unmarshal([]byte(raw), &lease); err == nil {
			t.Error("opaque lease accepted JSON")
		}
	}
}
func TestUnexpectedPostHandshakeControlRevokesPeer(t *testing.T) {
	f := setup(t)
	type result struct {
		p   *VerifiedPeer
		err error
	}
	done := make(chan result, 1)
	go func() { p, err := f.s.Accept(context.Background()); done <- result{p, err} }()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: f.path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(time.Second))
	challenge := make([]byte, 42)
	if _, err = io.ReadFull(c, challenge); err != nil {
		t.Fatal(err)
	}
	copy(challenge[:8], "OTTO-HST")
	if _, err = c.Write(challenge); err != nil {
		t.Fatal(err)
	}
	ack := make([]byte, 10)
	if _, err = io.ReadFull(c, ack); err != nil || string(ack[:8]) != "OTTO-ACK" {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil || r.p == nil {
		t.Fatal(r.err)
	}
	if _, err = c.Write([]byte("unexpected control")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.p.Done():
	case <-time.After(time.Second):
		t.Fatal("unknown post-handshake bytes did not revoke")
	}
	if _, err = r.p.Acquire(context.Background(), f.inspector); err == nil {
		t.Fatal("invalid stream retained sampling authority")
	}
	if err = r.p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestServerParentCancellationRevokesAndJoinsLeaseOwner(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	opts := f.options()
	opts.SocketPath = filepath.Join(f.dir, "parent", "host.sock")
	s, err := Listen(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	type result struct {
		p   *VerifiedPeer
		err error
	}
	done := make(chan result, 1)
	go func() { p, err := s.Accept(context.Background()); done <- result{p, err} }()
	client, err := Connect(context.Background(), ClientOptions{SocketPath: opts.SocketPath, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.artifact, Inspector: f.inspector})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(context.Background())
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	lease, err := r.p.Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-lease.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("owner cancellation did not revoke sampling")
	}
	short, stop := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer stop()
	if err = s.Close(short); !errors.Is(err, context.DeadlineExceeded) || s.ShutdownComplete() {
		t.Fatal("owner did not retain held sampling join", err)
	}
	lease.Release()
	if err = s.Close(context.Background()); err != nil || !s.ShutdownComplete() {
		t.Fatal(err)
	}
}
