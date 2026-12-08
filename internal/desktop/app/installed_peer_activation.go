package app

import (
	"context"
	"errors"
	"os"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/desktopipc"
	"otto/internal/processidentity"
	"syscall"
	"time"
)

// Command settlement is not daemon readiness: source restart/install return
// after launchctl settles. Only that epoch's activation retries a not-yet-created
// endpoint. Accepted EOF and authorization/identity/protocol failures never retry.
func (p *installedPeerLifetime) connectActivation(ctx context.Context, cancel context.CancelFunc, selected supervisor.PeerDeployment, inspector *processidentity.Inspector, proof installedPeerProof) (client installedPeerClient, err error) {
	budget := p.driver.activationBudget
	if budget <= 0 {
		budget = 40 * time.Second
	}
	delay := p.driver.activationDelay
	if delay <= 0 {
		delay = 50 * time.Millisecond
	}
	deadline := time.NewTimer(budget)
	stop, joined := make(chan struct{}), make(chan struct{})
	// Joined before returning, including success; the accepted client's context
	// remains owned by the epoch rather than expiring with the activation budget.
	go func() {
		defer close(joined)
		select {
		case <-ctx.Done():
		case <-stop:
		case <-deadline.C:
			cancel()
		}
	}()
	defer func() {
		close(stop)
		<-joined
		deadline.Stop()
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
	}()
	for {
		if err = proof.validate(ctx, inspector); err != nil {
			return nil, err
		}
		client, err = p.driver.connect(ctx, selected, inspector)
		installedPeerDiagnostic(4, err)
		if err == nil {
			return client, nil
		}
		if ctx.Err() != nil {
			return client, ctx.Err()
		}
		if !installedEndpointStarting(err) {
			return client, err
		}
		if client != nil {
			p.joinClient(client)
			client = nil
		}
		if err = proof.validate(ctx, inspector); err != nil {
			return nil, err
		}
		pause := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			pause.Stop()
			return nil, ctx.Err()
		case <-pause.C:
		}
		if delay < 500*time.Millisecond {
			delay *= 2
			if delay > 500*time.Millisecond {
				delay = 500 * time.Millisecond
			}
		}
	}
}

func installedEndpointStarting(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, bridge.ErrUnauthorized) || errors.Is(err, desktopipc.ErrUnauthorized) || errors.Is(err, desktopipc.ErrProtocol) || errors.Is(err, processidentity.ErrChanged) {
		return false
	}
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}
