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
	"path/filepath"
	"testing"
	"time"
)

type admissionClientResult struct {
	client *desktopipc.Client
	err    error
}

func actualCollectorAdmission(t *testing.T) (*desktopipc.PendingPeer, <-chan admissionClientResult, *processidentity.Inspector) {
	t.Helper()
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
	h := sha256.New()
	_, readErr := io.Copy(h, file)
	if err = errors.Join(readErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "otto-pa-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	artifact := desktopipc.Artifact{Path: exe, SHA256: hex.EncodeToString(h.Sum(nil))}
	socket := filepath.Join(dir, "owner", "host.sock")
	server, err := desktopipc.Listen(context.Background(), desktopipc.Options{Mode: desktopipc.CollectorAdmission, SocketPath: socket, OwnerUID: uint32(os.Getuid()), TrustedExecutable: artifact, Inspector: inspector})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	result := make(chan admissionClientResult, 1)
	go func() {
		client, err := desktopipc.ConnectRegistered(context.Background(), desktopipc.ClientOptions{SocketPath: socket, OwnerUID: uint32(os.Getuid()), TrustedExecutable: artifact, Inspector: inspector})
		result <- admissionClientResult{client, err}
	}()
	pending, err := server.AcceptPending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return pending, result, inspector
}
func TestConcreteDesktopAdmissionRegistersBeforeDistinctReady(t *testing.T) {
	pending, result, inspector := actualCollectorAdmission(t)
	select {
	case <-result:
		t.Fatal("ready before actual collector admission")
	default:
	}
	lease, err := pending.Peer().Acquire(context.Background(), inspector)
	if err != nil {
		t.Fatal(err)
	}
	id := lease.Identity()
	lease.Release()
	s := coreService(t)
	s.hostMode = HostModeNativePending
	s.sampler = newResourceSampler(&desktopRawFixture{map[processidentity.PID]uint64{id.PID: 7}})
	s.sampler.identity = inspector
	r, err := s.AdmitDesktopPeer(context.Background(), pending)
	if err != nil {
		t.Fatal(err)
	}
	connected := <-result
	if connected.err != nil || connected.client == nil {
		t.Fatal(connected.err)
	}
	defer connected.client.Close(context.Background())
	s.mu.Lock()
	actual := s.desktop
	s.mu.Unlock()
	if actual != r || !r.valid() || !pending.ShutdownComplete() {
		t.Fatal("ready without actual live registration/handshake join")
	}
	if s.Config().Enabled {
		t.Fatal("admission enabled consent")
	}
	if err = r.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestConcreteDesktopAdmissionDenialAndCanceledCallerJoin(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "headless", true: "canceled"}[canceled], func(t *testing.T) {
			pending, result, inspector := actualCollectorAdmission(t)
			s := coreService(t)
			s.sampler = newResourceSampler(&desktopRawFixture{map[processidentity.PID]uint64{}})
			s.sampler.identity = inspector
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if canceled {
				s.hostMode = HostModeNativePending
				cancel()
			} else {
				s.hostMode = HostModeHeadless
			}
			r, err := s.AdmitDesktopPeer(ctx, pending)
			if err == nil || r != nil {
				t.Fatal("denied transaction returned registration")
			}
			if canceled && !errors.Is(err, context.Canceled) {
				t.Fatal("caller diagnostic lost", err)
			}
			if !pending.ShutdownComplete() || !pending.Peer().ShutdownComplete() {
				t.Fatal("canceled caller prevented owned cleanup join")
			}
			select {
			case connected := <-result:
				if connected.client != nil || connected.err == nil {
					t.Fatal("denied transaction sent ready")
				}
			case <-time.After(time.Second):
				t.Fatal("denied client not released")
			}
			s.mu.Lock()
			actual := s.desktop
			s.mu.Unlock()
			if actual != nil {
				t.Fatal("denied transaction retained registration")
			}
		})
	}
}
