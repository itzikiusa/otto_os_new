package app

import (
	"context"
	"errors"
	"otto/internal/desktop/nativebridge"
	"otto/internal/processidentity"
)

// This record is minted only by the existing peer run loop after capture,
// authenticated connect, and post-connect native-proof validation. It retains
// the original accepted client and proof; a Ready message cannot construct it.
type peerAdmission struct {
	ctx       context.Context
	proof     installedPeerProof
	client    installedPeerClient
	inspector *processidentity.Inspector
}

func (p *installedPeerLifetime) signalAdmissionLocked() {
	if p.admissionChanged != nil {
		close(p.admissionChanged)
	}
	p.admissionChanged = make(chan struct{})
}
func (p *installedPeerLifetime) acceptAdmission(ctx context.Context, proof installedPeerProof, client installedPeerClient, inspector *processidentity.Inspector) error {
	if ctx == nil || proof == nil || client == nil || inspector == nil {
		return errors.New("authenticated native admission unavailable")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-proof.Done():
		return errors.New("native admission proof retired")
	case <-client.Done():
		return errors.New("native admission client retired")
	default:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ctx.Err() != nil {
		return errors.New("native peer lifetime closed before admission")
	}
	p.admission = &peerAdmission{ctx: ctx, proof: proof, client: client, inspector: inspector}
	p.connected = true
	p.lastErr = nil
	p.signalAdmissionLocked()
	return nil
}
func (p *installedPeerLifetime) assertAdmission(ctx context.Context, host *nativebridge.Host) error {
	if p == nil || ctx == nil {
		return errors.New("native admission requires owning context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	record := p.admission
	valid := host != nil && p.host == host && p.started && !p.closed && p.connected && p.ctx.Err() == nil
	p.mu.Unlock()
	if !valid || record == nil {
		return errors.New("authenticated native admission is not current")
	}
	select {
	case <-record.ctx.Done():
		return record.ctx.Err()
	case <-record.proof.Done():
		return errors.New("native admission proof retired")
	case <-record.client.Done():
		return errors.New("native admission client retired")
	default:
	}
	// Native reads may dispatch onto AppKit: never retain the peer mutex here.
	if err := record.proof.validate(ctx, record.inspector); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.admission != record || p.closed || !p.connected || p.ctx.Err() != nil {
		return errors.New("native admission changed during validation")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-record.ctx.Done():
		return record.ctx.Err()
	case <-record.proof.Done():
		return errors.New("native admission proof retired")
	case <-record.client.Done():
		return errors.New("native admission client retired")
	default:
		return nil
	}
}
func (p *installedPeerLifetime) awaitAdmission(ctx context.Context, host *nativebridge.Host) error {
	if p == nil || ctx == nil {
		return errors.New("native admission requires owning context")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p.mu.Lock()
		if host == nil || p.host != host || !p.started || p.closed || p.ctx.Err() != nil {
			p.mu.Unlock()
			return errors.New("native admission does not belong to live host")
		}
		connected, lastErr := p.connected, p.lastErr
		if p.admissionChanged == nil {
			p.admissionChanged = make(chan struct{})
		}
		changed := p.admissionChanged
		p.mu.Unlock()
		if connected {
			return p.assertAdmission(ctx, host)
		}
		if lastErr != nil {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.ctx.Done():
			return p.ctx.Err()
		case <-changed:
		}
	}
}
