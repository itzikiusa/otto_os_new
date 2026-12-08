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

type installedNativeProof struct{ receipt *hostreceipt.Receipt }

func (p installedNativeProof) validate(ctx context.Context, i *processidentity.Inspector) error {
	if p.receipt == nil || p.receipt.Mode() != hostreceipt.Installed {
		return errors.New("installed capture mode required")
	}
	_, err := p.receipt.Identity(ctx, i)
	return err
}
func (p installedNativeProof) Done() <-chan struct{} { return p.receipt.Done() }
func platformInstalledPeerDriver() (installedPeerDriver, error) {
	return installedPeerDriver{inspector: processidentity.NewInspector,
		capture: func(ctx context.Context, host *nativebridge.Host, i *processidentity.Inspector) (installedPeerProof, error) {
			r, err := host.CaptureTelemetryHost(ctx, i, nativebridge.TelemetryInstalled)
			if err != nil {
				return nil, err
			}
			return installedNativeProof{r}, nil
		},
		connect: func(ctx context.Context, p supervisor.PeerDeployment, i *processidentity.Inspector) (installedPeerClient, error) {
			client, err := desktopipc.ConnectRegistered(ctx, desktopipc.ClientOptions{SocketPath: p.SocketPath, OwnerUID: uint32(os.Getuid()), TrustedExecutable: desktopipc.Artifact{Path: p.Daemon.Path, SHA256: p.Daemon.SHA256}, Inspector: i})
			if client == nil {
				return nil, err
			}
			return client, err
		}}, nil
}
