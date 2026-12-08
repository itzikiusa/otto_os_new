//go:build darwin && cgo

package app

import (
	"context"
	"errors"
	"os"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/desktopipc"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
)

type ownedNativeProof struct{ receipt *hostreceipt.Receipt }

func (p ownedNativeProof) validate(ctx context.Context, i *processidentity.Inspector) error {
	if p.receipt == nil || p.receipt.Mode() != hostreceipt.Development {
		return errors.New("owned development capture mode required")
	}
	_, e := p.receipt.Identity(ctx, i)
	return e
}
func (p ownedNativeProof) Done() <-chan struct{} { return p.receipt.Done() }
func platformOwnedPeerDriver(expected processidentity.Basic) (installedPeerDriver, error) {
	captured := ownedExpected(expected)
	return installedPeerDriver{inspector: processidentity.NewInspector,
		capture: func(ctx context.Context, host *nativebridge.Host, i *processidentity.Inspector) (installedPeerProof, error) {
			r, e := host.CaptureTelemetryHost(ctx, i, nativebridge.TelemetryDevelopment)
			if e != nil {
				return nil, e
			}
			return ownedNativeProof{r}, nil
		},
		connect: func(ctx context.Context, p supervisor.PeerDeployment, i *processidentity.Inspector) (installedPeerClient, error) {
			c, e := desktopipc.ConnectRegistered(ctx, desktopipc.ClientOptions{SocketPath: p.SocketPath, OwnerUID: uint32(os.Getuid()), TrustedExecutable: desktopipc.Artifact{Path: p.Daemon.Path, SHA256: p.Daemon.SHA256}, Inspector: i, ExpectedPeer: &captured})
			if c == nil {
				return nil, e
			}
			return c, e
		},
	}, nil
}
