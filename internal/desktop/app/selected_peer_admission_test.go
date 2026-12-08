package app

import (
	"context"
	"errors"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"testing"
	"time"
)

// These controls run the existing real peer state machine with private transport
// owners. They establish its admission contract, not actual AppKit or IPC proof.
func admissionResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(time.Second):
		t.Fatal("admission waiter did not settle")
		return nil
	}
}
func admissionWait(p *installedPeerLifetime, h *nativebridge.Host) <-chan error {
	done := make(chan error, 1)
	go func() { done <- p.awaitAdmission(context.Background(), h) }()
	return done
}
func admissionStillWaiting(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("admission passed before authenticated connect settled: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
}

func TestSelectedPeerAdmissionWaitsForAuthenticatedConnection(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	p, _, h, ensure, _ := peerStateFixture(t, func(ctx context.Context, _ supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		close(entered)
		select {
		case <-release:
			return &peerTestClient{done: make(chan struct{})}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	defer p.Close(context.Background())
	done := admissionWait(p, h)
	admissionStillWaiting(t, done)
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	<-entered
	admissionStillWaiting(t, done)
	close(release)
	if err := admissionResult(t, done); err != nil {
		t.Fatal(err)
	}
	if err := p.assertAdmission(context.Background(), h); err != nil {
		t.Fatal(err)
	}
}
func TestSelectedPeerAdmissionRejectsAuthenticationFailure(t *testing.T) {
	refused := errors.New("synthetic authenticated registration refused")
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		return nil, refused
	})
	defer p.Close(context.Background())
	done := admissionWait(p, h)
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if err := admissionResult(t, done); !errors.Is(err, refused) {
		t.Fatalf("registration failure lost: %v", err)
	}
	if err := p.assertAdmission(context.Background(), h); err == nil {
		t.Fatal("refused peer granted startup")
	}
}
func TestSelectedPeerAdmissionRejectsForeignHostAndClosedLifetime(t *testing.T) {
	p, _, h, _, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		t.Fatal("unexpected connect")
		return nil, nil
	})
	if err := p.awaitAdmission(context.Background(), &nativebridge.Host{}); err == nil {
		t.Fatal("foreign native host accepted")
	}
	done := admissionWait(p, h)
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := admissionResult(t, done); err == nil {
		t.Fatal("closed lifetime admitted")
	}
}
func TestSelectedPeerAdmissionWaitCancellationDoesNotCancelOwner(t *testing.T) {
	p, _, h, _, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		t.Fatal("unexpected connect")
		return nil, nil
	})
	defer p.Close(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.awaitAdmission(ctx, h); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if p.ctx.Err() != nil {
		t.Fatal("waiter cancellation killed actual owner")
	}
}
func TestSelectedPeerAdmissionRevokedByActualAcceptedClientEOF(t *testing.T) {
	client := &peerTestClient{done: make(chan struct{})}
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		return client, nil
	})
	defer p.Close(context.Background())
	done := admissionWait(p, h)
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if err := admissionResult(t, done); err != nil {
		t.Fatal(err)
	}
	client.once.Do(func() { close(client.done) })
	if err := p.assertAdmission(context.Background(), h); err == nil {
		t.Fatal("accepted EOF remained startup-ready")
	}
	if err := admissionResult(t, admissionWait(p, h)); err == nil {
		t.Fatal("EOF minted another admission")
	}
}
func TestSelectedPeerAdmissionRevokedByNativeProofRetirement(t *testing.T) {
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		return &peerTestClient{done: make(chan struct{})}, nil
	})
	defer p.Close(context.Background())
	var proof *peerTestProof
	p.driver.capture = func(_ context.Context, _ *nativebridge.Host, i *processidentity.Inspector) (installedPeerProof, error) {
		proof = &peerTestProof{done: make(chan struct{}), inspector: i}
		return proof, nil
	}
	done := admissionWait(p, h)
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if err := admissionResult(t, done); err != nil {
		t.Fatal(err)
	}
	close(proof.done)
	if err := p.assertAdmission(context.Background(), h); err == nil {
		t.Fatal("retired native proof remained startup-ready")
	}
}
