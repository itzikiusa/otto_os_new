//go:build darwin || linux

package desktopipc

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func admissionFixture(t *testing.T) *ipcFixture {
	t.Helper()
	f := setup(t)
	if err := f.s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	options := f.options()
	options.Mode = CollectorAdmission
	var err error
	f.s, err = Listen(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

type connectedRegistration struct {
	client *Client
	err    error
}

func (f *ipcFixture) registeredClient(ctx context.Context) <-chan connectedRegistration {
	result := make(chan connectedRegistration, 1)
	go func() {
		client, err := ConnectRegistered(ctx, ClientOptions{SocketPath: f.path, OwnerUID: uint32(os.Getuid()), TrustedExecutable: f.artifact, Inspector: f.inspector})
		result <- connectedRegistration{client, err}
	}()
	return result
}
func TestAdmissionIsDistinctFromAuthenticatedTransport(t *testing.T) {
	f := admissionFixture(t)
	if _, err := f.s.Accept(context.Background()); err == nil {
		t.Fatal("admission endpoint accepted transport-only API")
	}
	connected := f.registeredClient(context.Background())
	pending, err := f.s.AcceptPending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pending.Peer() == nil {
		t.Fatal("no authenticated opaque peer")
	}
	select {
	case result := <-connected:
		if result.client != nil {
			result.client.Close(context.Background())
		}
		t.Fatal("client ready before actual admission", result.err)
	default:
	}
	lease, err := pending.Peer().Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	if err = pending.ConfirmAdmission(context.Background()); err != nil {
		t.Fatal(err)
	}
	result := <-connected
	if result.err != nil || result.client == nil {
		t.Fatal(result.err)
	}
	defer result.client.Close(context.Background())
	if err = pending.ConfirmAdmission(context.Background()); err == nil {
		t.Fatal("admission confirmed twice")
	}
	if !pending.ShutdownComplete() {
		t.Fatal("admission handoff watcher not joined")
	}
	// The accepted connection outlives the completed pending handshake owner.
	lease, err = pending.Peer().Acquire(context.Background(), f.inspector)
	if err != nil {
		t.Fatal("admitted transport revoked at handoff", err)
	}
	lease.Release()

}
func TestRegisteredClientRefusesTransportOnlyACK(t *testing.T) {
	f := setup(t)
	if _, err := f.s.AcceptPending(context.Background()); err == nil {
		t.Fatal("transport endpoint allowed pending admission")
	}
	accepted := make(chan error, 1)
	go func() { _, err := f.s.Accept(context.Background()); accepted <- err }()
	result := <-f.registeredClient(context.Background())
	if result.client != nil {
		result.client.Close(context.Background())
		t.Fatal("transport ACK represented collector readiness")
	}
	if !errors.Is(result.err, ErrProtocol) {
		t.Fatal("wrong ACK not rejected", result.err)
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
}
func TestPendingAdmissionCloseAndCallerCancelRevokeBeforeACK(t *testing.T) {
	for _, cancelCaller := range []bool{false, true} {
		t.Run(map[bool]string{false: "explicit-close", true: "caller-cancel"}[cancelCaller], func(t *testing.T) {
			f := admissionFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			connected := f.registeredClient(context.Background())
			pending, err := f.s.AcceptPending(ctx)
			if err != nil {
				t.Fatal(err)
			}
			lease, err := pending.Peer().Acquire(context.Background(), f.inspector)
			if err != nil {
				t.Fatal(err)
			}
			if cancelCaller {
				cancel()
			} else {
				short, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer stop()
				if err = pending.Close(short); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("held work not retained", err)
				}
			}
			select {
			case <-pending.Peer().Done():
			case <-time.After(time.Second):
				t.Fatal("pending not revoked")
			}
			result := <-connected
			if result.client != nil || result.err == nil {
				t.Fatal("rejected pending admission became ready")
			}
			if pending.ShutdownComplete() {
				t.Fatal("pending owner lost admitted lease")
			}
			if err = pending.ConfirmAdmission(context.Background()); err == nil {
				t.Fatal("revoked admission confirmed")
			}
			lease.Release()
			if err = pending.Close(context.Background()); err != nil || !pending.ShutdownComplete() {
				t.Fatal(err)
			}
		})
	}
}
func TestPendingAdmissionOriginalDeadlineAndUnknownMode(t *testing.T) {
	f := admissionFixture(t)
	options := f.options()
	options.Mode = AcknowledgmentMode(99)
	if _, err := Listen(context.Background(), options); err == nil {
		t.Fatal("unknown protocol mode accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	connected := f.registeredClient(context.Background())
	pending, err := f.s.AcceptPending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	select {
	case <-pending.Peer().Done():
	case <-time.After(time.Second):
		t.Fatal("original pending deadline not retained")
	}
	if err = pending.ConfirmAdmission(context.Background()); err == nil {
		t.Fatal("deadline expired pending admitted")
	}
	result := <-connected
	if result.client != nil || result.err == nil {
		t.Fatal("deadline bypassed")
	}
	if err = pending.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
