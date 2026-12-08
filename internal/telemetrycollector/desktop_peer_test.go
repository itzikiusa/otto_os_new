//go:build darwin || linux

package telemetrycollector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	usageSampler "otto/internal/usage/sampler"
	"path/filepath"
	"testing"
	"time"
)

type peerCollectorFixture struct {
	inspector *processidentity.Inspector
	server    *desktopipc.Server
	client    *desktopipc.Client
	peer      *desktopipc.VerifiedPeer
	identity  processidentity.Basic
}

func actualPeerForCollector(t *testing.T) *peerCollectorFixture {
	t.Helper()
	ctx := context.Background()
	inspector, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	_, readErr := io.Copy(hash, file)
	if err = errors.Join(readErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "otto-tp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	artifact := desktopipc.Artifact{Path: exe, SHA256: hex.EncodeToString(hash.Sum(nil))}
	socket := filepath.Join(dir, "ipc", "host.sock")
	server, err := desktopipc.Listen(ctx, desktopipc.Options{SocketPath: socket, OwnerUID: uint32(os.Getuid()), TrustedExecutable: artifact, Inspector: inspector})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	accepted := make(chan *desktopipc.VerifiedPeer, 1)
	failed := make(chan error, 1)
	go func() {
		p, err := server.Accept(ctx)
		if err != nil {
			failed <- err
		} else {
			accepted <- p
		}
	}()
	client, err := desktopipc.Connect(ctx, desktopipc.ClientOptions{SocketPath: socket, OwnerUID: uint32(os.Getuid()), TrustedExecutable: artifact, Inspector: inspector})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	var peer *desktopipc.VerifiedPeer
	select {
	case peer = <-accepted:
	case err = <-failed:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("real kernel peer not accepted")
	}
	lease, err := peer.Acquire(ctx, inspector)
	if err != nil {
		t.Fatal(err)
	}
	id := lease.Identity()
	lease.Release()
	return &peerCollectorFixture{inspector, server, client, peer, id}
}
func configurePeerSampler(t *testing.T, f *peerCollectorFixture) (*Service, *desktopRawFixture) {
	t.Helper()
	s := coreService(t)
	raw := &desktopRawFixture{map[processidentity.PID]uint64{f.identity.PID: 7}}
	s.sampler = newResourceSampler(raw)
	s.sampler.identity = f.inspector
	s.hostMode = HostModeNativePending
	return s, raw
}
func TestDesktopPeerRequiresOpaqueActualInspectorAndNativePending(t *testing.T) {
	f := actualPeerForCollector(t)
	s, raw := configurePeerSampler(t, f)
	if _, err := s.RegisterDesktopPeer(context.Background(), nil); err == nil {
		t.Fatal("nil issuer accepted")
	}
	s.hostMode = HostModeHeadless
	if _, err := s.RegisterDesktopPeer(context.Background(), f.peer); err == nil {
		t.Fatal("peer switched headless mode")
	}
	s.hostMode = HostModeNativePending
	other, err := processidentity.NewInspector()
	if err != nil {
		t.Fatal(err)
	}
	s.sampler.identity = other
	if _, err = s.RegisterDesktopPeer(context.Background(), f.peer); err == nil {
		t.Fatal("foreign Inspector accepted")
	}
	s.sampler.identity = f.inspector
	raw.coalitions[f.identity.PID] = 0
	if _, err = s.RegisterDesktopPeer(context.Background(), f.peer); err == nil {
		t.Fatal("missing actual coalition accepted")
	}
	raw.coalitions[f.identity.PID] = 7
	r, err := s.RegisterDesktopPeer(context.Background(), f.peer)
	if err != nil {
		t.Fatal(err)
	}
	if s.Config().Enabled {
		t.Fatal("peer authentication granted telemetry consent")
	}
	if _, err = s.RegisterDesktopPeer(context.Background(), f.peer); err == nil {
		t.Fatal("duplicate registration replaced authority")
	}
	targets, err := r.discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) == 0 || targets[0].label != "desktop" || !sameDesktopIdentity(targets[0].identity, f.identity) {
		t.Fatal("installed host absent from source targets", targets)
	}
	// Source permits sixteen owned identities total: one desktop, fifteen WK.
	web := "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU"
	reader := &desktopReaderFixture{ids: map[processidentity.PID]processidentity.Basic{f.identity.PID: f.identity}}
	for n := 1; n <= 20; n++ {
		id := cloneDesktopIdentity(f.identity)
		id.PID += processidentity.PID(100000 + n)
		id.Executable = &web
		reader.ids[id.PID] = id
		raw.coalitions[id.PID] = 7
	}
	r.reader = reader
	r.discovered = time.Time{}
	targets, err = r.discover(context.Background())
	if err != nil || len(targets) != 16 || targets[0].label != "desktop" {
		t.Fatal("source owned sixteen cap drift", len(targets), err)
	}
	ordinary := append([]resourceTarget{{"daemon", f.identity}}, targets...)
	if got := deduplicateResourceTargets(ordinary); len(got) != len(targets) || got[0].label != "daemon" {
		t.Fatal("same PID counted twice", got)
	}
	if err = r.Close(context.Background()); err != nil || !r.ShutdownComplete() {
		t.Fatal(err)
	}
	if _, err = s.RegisterDesktopPeer(context.Background(), f.peer); err != nil {
		t.Fatal("closed registration prevented live reconnect", err)
	}
}
func TestDesktopPeerEOFRetainsFullSampleAndPreventsPublication(t *testing.T) {
	f := actualPeerForCollector(t)
	s, _ := configurePeerSampler(t, f)
	raw := &peerSampleRaw{host: f.identity, started: make(chan struct{}), resume: make(chan struct{})}
	s.sampler.raw = raw
	r, err := s.RegisterDesktopPeer(context.Background(), f.peer)
	if err != nil {
		t.Fatal(err)
	}
	// Keep all ownership real; deterministic raw child resources model the same
	// boundary existing native receipt tests use, without an actual WebKit launch.
	web := "/System/Library/Frameworks/WebKit.framework/XPCServices/com.apple.WebKit.GPU.xpc/Contents/MacOS/com.apple.WebKit.GPU"
	raw.child = processidentity.Basic{PID: f.identity.PID + 100000, RealUID: f.identity.RealUID, Executable: &web, Birth: processidentity.Birth{Seconds: 1}}
	r.reader = &desktopReaderFixture{ids: map[processidentity.PID]processidentity.Basic{f.identity.PID: f.identity, raw.child.PID: raw.child}}
	s.config.Enabled = true
	sampled := make(chan error, 1)
	go func() { sampled <- s.sampleResources(context.Background()) }()
	select {
	case <-raw.started:
	case <-time.After(2 * time.Second):
		t.Fatal("UI sampling not entered")
	}
	if err = f.client.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-f.peer.Done():
	case <-time.After(time.Second):
		t.Fatal("EOF not revoked")
	}
	select {
	case <-raw.revoked:
	case <-time.After(time.Second):
		t.Fatal("actual UI sample context not revoked")
	}
	if f.peer.ShutdownComplete() {
		t.Fatal("sampling lease released before raw sample joined")
	}
	close(raw.resume)
	if err = <-sampled; err != nil {
		t.Fatal("desktop revocation canceled ordinary daemon tick", err)
	}
	if err = r.Close(context.Background()); err != nil || !r.ShutdownComplete() {
		t.Fatal(err)
	}
	if err = f.peer.Close(context.Background()); err != nil || !f.peer.ShutdownComplete() {
		t.Fatal("sampling lease did not join", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ordinary := false
	for _, point := range s.points.points {
		if point.Process == "ui-gpu" || point.Process == "desktop" {
			t.Fatal("revoked native aggregate published")
		}
		if point.Process == "daemon" {
			ordinary = true
		}
	}
	if !ordinary {
		t.Fatal("ordinary daemon measurement was lost on peer EOF")
	}
}

type peerSampleRaw struct {
	host, child              processidentity.Basic
	started, resume, revoked chan struct{}
}

func (f *peerSampleRaw) Snapshot(ctx context.Context, id processidentity.Basic) (usageSampler.ProcessResourceSnapshot, bool, error) {
	if id.PID == f.child.PID {
		f.revoked = make(chan struct{})
		close(f.started)
		<-ctx.Done()
		close(f.revoked)
		<-f.resume
		return usageSampler.ProcessResourceSnapshot{}, false, ctx.Err()
	}
	return usageSampler.ProcessResourceSnapshot{Identity: id, Process: usageSampler.Process{Present: true, ResidentBytes: 1048576}}, true, nil
}
func (f *peerSampleRaw) ResourceCoalition(context.Context, processidentity.Basic) (uint64, bool, error) {
	return 7, true, nil
}
func (f *peerSampleRaw) LoadAverage(context.Context) (float64, error) { return 0, nil }

func TestDesktopPeerLeaseHeldUntilFinalPublicationAndServiceJoin(t *testing.T) {
	f := actualPeerForCollector(t)
	s, _ := configurePeerSampler(t, f)
	r, err := s.RegisterDesktopPeer(context.Background(), f.peer)
	if err != nil {
		t.Fatal(err)
	}
	s.config.Enabled = true
	arrived, resume := make(chan struct{}), make(chan struct{})
	s.samplePublish = &samplePublishBarrier{arrived, resume}
	sampleDone := make(chan error, 1)
	go func() { sampleDone <- s.sampleResources(context.Background()) }()
	<-arrived
	if err = f.client.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-f.peer.Done()
	if f.peer.ShutdownComplete() {
		t.Fatal("lease ended before publication fence")
	}
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err = s.Close(short); !errors.Is(err, context.DeadlineExceeded) || s.ShutdownComplete() {
		t.Fatal("collector freed admitted peer sample", err)
	}
	close(resume)
	if err = <-sampleDone; err != nil {
		t.Fatal(err)
	}
	if err = s.Close(context.Background()); err != nil || !s.ShutdownComplete() || !r.ShutdownComplete() {
		t.Fatal("peer registration/monitor not joined", err)
	}
}
