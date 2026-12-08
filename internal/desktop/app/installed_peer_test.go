package app

import (
	"context"
	"errors"
	"net/http"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type peerTestSource struct {
	changes chan supervisor.PeerChange
	unsub   atomic.Int32
}

func (s *peerTestSource) SubscribePeerChanges() (<-chan supervisor.PeerChange, func(), error) {
	return s.changes, func() { s.unsub.Add(1) }, nil
}

type peerTestProof struct {
	done      chan struct{}
	inspector *processidentity.Inspector
}

func (p *peerTestProof) validate(ctx context.Context, i *processidentity.Inspector) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if i != p.inspector {
		return errors.New("different Inspector")
	}
	return nil
}
func (p *peerTestProof) Done() <-chan struct{} { return p.done }

type peerTestClient struct {
	done   chan struct{}
	once   sync.Once
	closed atomic.Int32
}

func (c *peerTestClient) Close(context.Context) error {
	c.closed.Add(1)
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *peerTestClient) Done() <-chan struct{} { return c.done }
func (c *peerTestClient) ShutdownComplete() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
func peerStateFixture(t *testing.T, connect func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error)) (*installedPeerLifetime, *peerTestSource, *nativebridge.Host, chan struct{}, *atomic.Int32) {
	t.Helper()
	source := &peerTestSource{changes: make(chan supervisor.PeerChange, 2)}
	source.changes <- supervisor.PeerChange{Epoch: 0}
	inspector := &processidentity.Inspector{}
	captures := &atomic.Int32{}
	driver := installedPeerDriver{inspector: func() (*processidentity.Inspector, error) { return inspector, nil }, capture: func(ctx context.Context, h *nativebridge.Host, i *processidentity.Inspector) (installedPeerProof, error) {
		captures.Add(1)
		return &peerTestProof{make(chan struct{}), i}, nil
	}, connect: connect}
	p := newInstalledPeerState(context.Background(), source, driver)
	h := &nativebridge.Host{}
	ensure := make(chan struct{})
	if e := p.bind(h, ensure); e != nil {
		t.Fatal(e)
	}
	return p, source, h, ensure, captures
}
func TestInstalledPeerGatesCaptureAndRetainsPartialConnectUntilJoined(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	client := &peerTestClient{done: make(chan struct{})}
	p, source, h, ensure, captures := peerStateFixture(t, func(ctx context.Context, _ supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		close(entered)
		<-release
		return client, ctx.Err()
	})
	if e := p.documentReady(context.Background(), &nativebridge.Host{}); e == nil {
		t.Fatal("different native Host accepted")
	}
	if captures.Load() != 0 {
		t.Fatal("captured before ready")
	}
	if e := p.documentReady(context.Background(), h); e != nil {
		t.Fatal(e)
	}
	if captures.Load() != 0 {
		t.Fatal("captured before ensure settled")
	}
	close(ensure)
	<-entered
	short, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if e := p.Close(short); e == nil || p.ShutdownComplete() {
		t.Fatal("held partial connect falsely joined", e)
	}
	close(release)
	if e := p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !p.ShutdownComplete() || !client.ShutdownComplete() || client.closed.Load() != 1 || source.unsub.Load() != 1 {
		t.Fatal("partial client/subscription ownership leaked")
	}
}
func TestInstalledPeerCommandEpochReplacesOnlyAfterOldClientJoin(t *testing.T) {
	clients := make(chan *peerTestClient, 4)
	var calls atomic.Int32
	p, source, h, ensure, captures := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		c := &peerTestClient{done: make(chan struct{})}
		calls.Add(1)
		clients <- c
		return c, nil
	})
	close(ensure)
	if e := p.documentReady(context.Background(), h); e != nil {
		t.Fatal(e)
	}
	first := <-clients
	source.changes <- supervisor.PeerChange{Epoch: 1, GenerationID: "next"}
	second := <-clients
	if !first.ShutdownComplete() {
		t.Fatal("replacement admitted before previous client join")
	}
	// EOF alone must retire; retry waits for a real command completion, not polling.
	second.once.Do(func() { close(second.done) })
	time.Sleep(10 * time.Millisecond)
	if calls.Load() != 2 {
		t.Fatal("EOF started unsignaled polling reconnect")
	}
	source.changes <- supervisor.PeerChange{Epoch: 2, GenerationID: "next"}
	third := <-clients
	if e := p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if !third.ShutdownComplete() || captures.Load() != 3 || source.unsub.Load() != 1 {
		t.Fatal("epoch/capture/cleanup mismatch")
	}
}
func TestInstalledPeerUnboundCloseIsInert(t *testing.T) {
	source := &peerTestSource{changes: make(chan supervisor.PeerChange)}
	p := newInstalledPeerState(context.Background(), source, installedPeerDriver{})
	if e := p.Close(context.Background()); e != nil || !p.ShutdownComplete() || source.unsub.Load() != 0 {
		t.Fatal(e)
	}
	if e := p.bind(&nativebridge.Host{}, make(chan struct{})); e == nil {
		t.Fatal("closed peer lifetime rebound")
	}
}
func TestInstalledPeerCommonRunnerSignalsOnlyCapturedNativeHost(t *testing.T) {
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		return nil, errors.New("private refused admission")
	})
	l := &InstalledLifecycle{peer: p}
	c := nativeRunCapabilities{installed: l}
	if e := c.nativeDocumentReady(context.Background(), &nativebridge.Host{}); e == nil {
		t.Fatal("common runner signaled foreign host")
	}
	if e := c.nativeDocumentReady(context.Background(), h); e != nil {
		t.Fatal(e)
	}
	close(ensure)
	if e := p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := (nativeRunCapabilities{}).nativeDocumentReady(context.Background(), nil); e != nil {
		t.Fatal("development readiness path changed", e)
	}
}
func TestInstalledPeerOptionsRequireExplicitOptInAndCapturedHostPlan(t *testing.T) {
	host, assets, calls, _ := installedFixture(t, nil)
	shell := installedShellFunc(func(context.Context, InstalledBoot) error { t.Fatal("unpaired peer reached native shell"); return nil })
	peer := &supervisor.PeerDeployment{SocketPath: "/private/unselected.sock", AllowWailsNativeOrigin: true}
	for _, enabled := range []bool{false, true} {
		if e := RunInstalled(context.Background(), InstalledOptions{Supervisor: host, Assets: assets, Shell: shell, NativeTelemetry: enabled, Peer: peer}); e == nil {
			t.Fatal("unpaired/implicit peer admitted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("constructor performed daemon work")
	}
}
func TestInstalledPeerRevokedNativeProofCancelsHeldHandshake(t *testing.T) {
	proofDone, connectEntered, cancelSeen := make(chan struct{}), make(chan struct{}), make(chan struct{})
	p, _, h, ensure, _ := peerStateFixture(t, func(ctx context.Context, _ supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		close(connectEntered)
		<-ctx.Done()
		close(cancelSeen)
		return nil, ctx.Err()
	})
	p.driver.capture = func(_ context.Context, _ *nativebridge.Host, i *processidentity.Inspector) (installedPeerProof, error) {
		return &peerTestProof{proofDone, i}, nil
	}
	close(ensure)
	if e := p.documentReady(context.Background(), h); e != nil {
		t.Fatal(e)
	}
	<-connectEntered
	close(proofDone)
	select {
	case <-cancelSeen:
	case <-time.After(30 * time.Millisecond):
		_ = p.Close(context.Background())
		t.Fatal("native proof revocation did not cancel held REG handshake")
	}
	if e := p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}
func TestInstalledPeerCommandEpochCancelsHeldHandshakeBeforeReplacement(t *testing.T) {
	entered, canceled := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	p, source, h, ensure, _ := peerStateFixture(t, func(ctx context.Context, _ supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return nil, ctx.Err()
		}
		return nil, errors.New("private refused replacement")
	})
	close(ensure)
	if e := p.documentReady(context.Background(), h); e != nil {
		t.Fatal(e)
	}
	<-entered
	source.changes <- supervisor.PeerChange{Epoch: 1, GenerationID: "next"}
	select {
	case <-canceled:
	case <-time.After(30 * time.Millisecond):
		_ = p.Close(context.Background())
		t.Fatal("command epoch did not cancel held old handshake")
	}
	if e := p.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
}

func TestInstalledPeerDrainFencesSupervisorWhileHandshakeIsHeld(t *testing.T) {
	host, _, _, _ := installedFixture(t, http.NotFoundHandler())
	l, err := NewInstalledLifecycle(context.Background(), host)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	p, _, h, ensure, _ := peerStateFixture(t, func(ctx context.Context, _ supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		close(entered)
		<-release
		return nil, ctx.Err()
	})
	l.peer = p
	router, _ := installedRouter()
	if err = l.bindEvents(router); err != nil {
		t.Fatal(err)
	}
	close(ensure)
	if err = p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	<-entered
	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	drainErr := l.Drain(short)
	_, statusErr := host.DaemonStatus(context.Background())
	close(release)
	if err = l.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if drainErr == nil || !errors.Is(statusErr, supervisor.ErrClosed) {
		t.Fatal("new supervisor work survived installed drain fence", drainErr, statusErr)
	}
}
