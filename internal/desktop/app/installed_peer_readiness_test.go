package app

import (
	"context"
	"errors"
	"os"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestInstalledPeerSettledEpochWaitsForTransientSocketCreation(t *testing.T) {
	var calls atomic.Int32
	admitted := make(chan *peerTestClient, 1)
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		if calls.Add(1) == 1 {
			return nil, &os.PathError{Op: "stat", Path: "synthetic-owned-endpoint", Err: os.ErrNotExist}
		}
		c := &peerTestClient{done: make(chan struct{})}
		admitted <- c
		return c, nil
	})
	defer p.Close(context.Background())
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	select {
	case <-admitted:
	case <-time.After(750 * time.Millisecond):
		t.Fatal("settled command attempted absent socket once then never retried its owned activation")
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d attempts, want one transient failure then admission", calls.Load())
	}
}

func TestInstalledPeerActivationOnlyRetriesUnavailableEndpoint(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{os.ErrNotExist, true}, {syscall.ECONNREFUSED, true},
		{desktopipc.ErrUnauthorized, false}, {desktopipc.ErrProtocol, false}, {processidentity.ErrChanged, false},
		{errors.Join(os.ErrNotExist, desktopipc.ErrUnauthorized), false},
		{errors.Join(syscall.ECONNREFUSED, context.Canceled), false}, {errors.New("synthetic unknown"), false},
	} {
		if got := installedEndpointStarting(tc.err); got != tc.want {
			t.Fatalf("retry classification got %v want %v", got, tc.want)
		}
	}
}
func TestInstalledPeerActivationBudgetAndDrainAreOwned(t *testing.T) {
	for _, drain := range []bool{false, true} {
		t.Run(map[bool]string{false: "budget", true: "drain"}[drain], func(t *testing.T) {
			var calls atomic.Int32
			first := make(chan struct{})
			p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
				if calls.Add(1) == 1 {
					close(first)
				}
				return nil, syscall.ECONNREFUSED
			})
			p.driver.activationBudget = 25 * time.Millisecond
			p.driver.activationDelay = time.Millisecond
			close(ensure)
			if err := p.documentReady(context.Background(), h); err != nil {
				t.Fatal(err)
			}
			<-first
			if !drain {
				time.Sleep(75 * time.Millisecond)
				if p.ctx.Err() != nil {
					t.Fatal("activation timeout canceled whole native lifetime")
				}
				before := calls.Load()
				time.Sleep(20 * time.Millisecond)
				if calls.Load() != before {
					t.Fatal("expired activation continued retrying")
				}
			}
			if err := p.Close(context.Background()); err != nil || !p.ShutdownComplete() {
				t.Fatal("activation retry did not join", err)
			}
			before := calls.Load()
			time.Sleep(20 * time.Millisecond)
			if calls.Load() != before {
				t.Fatal("retry survived drain")
			}
		})
	}
}
func TestInstalledPeerNewEpochRevokesTransientActivation(t *testing.T) {
	first := make(chan struct{})
	admitted := make(chan struct{}, 1)
	p, source, h, ensure, _ := peerStateFixture(t, func(ctx context.Context, s supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		if s.SocketPath == "next" {
			admitted <- struct{}{}
			return &peerTestClient{done: make(chan struct{})}, nil
		}
		select {
		case <-first:
		default:
			close(first)
		}
		return nil, os.ErrNotExist
	})
	defer p.Close(context.Background())
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	<-first
	source.changes <- supervisor.PeerChange{Epoch: 1, Deployment: supervisor.PeerDeployment{SocketPath: "next"}}
	select {
	case <-admitted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("new epoch did not cancel old activation wait")
	}
}
func TestInstalledPeerAcceptedClientOutlivesActivationBudget(t *testing.T) {
	accepted := make(chan context.Context, 1)
	p, _, h, ensure, _ := peerStateFixture(t, func(ctx context.Context, _ supervisor.PeerDeployment, _ *processidentity.Inspector) (installedPeerClient, error) {
		accepted <- ctx
		return &peerTestClient{done: make(chan struct{})}, nil
	})
	p.driver.activationBudget = 20 * time.Millisecond
	defer p.Close(context.Background())
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	ctx := <-accepted
	time.Sleep(60 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("accepted client inherited activation deadline")
	}
}

type activationRevokedProof struct {
	checks   atomic.Int32
	rejected chan struct{}
	done     chan struct{}
}

func (p *activationRevokedProof) Done() <-chan struct{} { return p.done }
func (p *activationRevokedProof) validate(ctx context.Context, _ *processidentity.Inspector) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.checks.Add(1) >= 3 {
		select {
		case <-p.rejected:
		default:
			close(p.rejected)
		}
		return processidentity.ErrChanged
	}
	return nil
}
func TestInstalledPeerActivationRevalidatesNativeProofAfterTransientFailure(t *testing.T) {
	var calls atomic.Int32
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		calls.Add(1)
		return nil, os.ErrNotExist
	})
	proof := &activationRevokedProof{rejected: make(chan struct{}), done: make(chan struct{})}
	p.driver.capture = func(context.Context, *nativebridge.Host, *processidentity.Inspector) (installedPeerProof, error) {
		return proof, nil
	}
	defer p.Close(context.Background())
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	select {
	case <-proof.rejected:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("native identity was not revalidated after unavailable endpoint")
	}
	time.Sleep(60 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("revoked native proof retried connection")
	}
}
func TestInstalledPeerActivationDoesNotRetryAuthorizationFailure(t *testing.T) {
	var calls atomic.Int32
	first := make(chan struct{})
	p, _, h, ensure, _ := peerStateFixture(t, func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error) {
		if calls.Add(1) == 1 {
			close(first)
		}
		return nil, desktopipc.ErrUnauthorized
	})
	defer p.Close(context.Background())
	close(ensure)
	if err := p.documentReady(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	<-first
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("authorization failure retried without a new command epoch")
	}
}
