package app

import (
	"context"
	"errors"
	"io"
	"net"
	"otto/internal/desktop/ownedchild"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type selectedPipeChild struct {
	parent    net.Conn
	waited    chan struct{}
	waitCalls atomic.Int32
}

func (c *selectedPipeChild) Control() io.ReadWriteCloser { return c.parent }
func (c *selectedPipeChild) Wait() error                 { c.waitCalls.Add(1); <-c.waited; return nil }
func selectedChildFixture(t *testing.T) (ownedchild.Start, *selectedPipeChild, func(context.Context) (ownedchild.Child, error), <-chan struct{}) {
	t.Helper()
	request := ownedchild.Start{Version: 1, DataDir: "/synthetic/profile", LogDir: "/synthetic/log", UIAssetDir: "/synthetic/ui", SQLWorkerPath: "/synthetic/sql", Port: 17700, Desktop: ownedchild.Artifact{Path: "/synthetic/desktop", SHA256: strings.Repeat("a", 64)}, Daemon: ownedchild.Artifact{Path: "/synthetic/daemon", SHA256: strings.Repeat("b", 64)}, SocketPath: "/synthetic/peer.sock"}
	parent, child := net.Pipe()
	owner := &selectedPipeChild{parent: parent, waited: make(chan struct{})}
	received := make(chan struct{})
	start := func(context.Context) (ownedchild.Child, error) {
		go func() {
			defer close(owner.waited)
			defer child.Close()
			actual, err := ownedchild.ReadStart(child)
			if err != nil {
				return
			}
			if actual.DataDir != request.DataDir || actual.Port != request.Port {
				t.Error("original Start selectors changed")
			}
			if err := ownedchild.WriteReady(child, ownedchild.Ready{Version: 1, Address: "127.0.0.1:17700"}); err != nil {
				return
			}
			close(received)
			_, _ = io.Copy(io.Discard, child)
		}()
		return owner, nil
	}
	t.Cleanup(func() { _ = parent.Close(); _ = child.Close() })
	return request, owner, start, received
}
func TestSelectedChildLifetimeDoesNotGrantAdmissionAtListenerReady(t *testing.T) {
	request, child, start, received := selectedChildFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	owner := newSelectedChildOwner(context.Background(), request, start, func(ctx context.Context, _ ownedchild.Ready) error {
		close(entered)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	result := make(chan error, 1)
	go func() { result <- owner.Start(context.Background()) }()
	<-received
	<-entered
	select {
	case err := <-result:
		t.Fatalf("listener Ready skipped authenticated admission: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("admission did not settle")
	}
	if child.waitCalls.Load() > 1 || owner.ShutdownComplete() {
		t.Fatal("original child ownership lost before shutdown")
	}
	if err := owner.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !owner.ShutdownComplete() || child.waitCalls.Load() != 1 {
		t.Fatal("original child sole Wait not joined")
	}
}
func TestSelectedChildLifetimeFailedAdmissionJoinsOriginalChild(t *testing.T) {
	request, child, start, _ := selectedChildFixture(t)
	refused := errors.New("synthetic native admission refused")
	owner := newSelectedChildOwner(context.Background(), request, start, func(context.Context, ownedchild.Ready) error { return refused })
	if err := owner.Start(context.Background()); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if err := owner.Close(context.Background()); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if !owner.ShutdownComplete() || child.waitCalls.Load() != 1 {
		t.Fatal("failed admission leaked original child")
	}
}
func TestSelectedChildLifetimeCancellationBeforeStartCannotSpawn(t *testing.T) {
	request, _, _, _ := selectedChildFixture(t)
	var calls atomic.Int32
	owner := newSelectedChildOwner(context.Background(), request, func(context.Context) (ownedchild.Child, error) {
		calls.Add(1)
		return nil, errors.New("unexpected spawn")
	}, func(context.Context, ownedchild.Ready) error { return nil })
	if err := owner.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := owner.Start(context.Background()); err == nil {
		t.Fatal("closed owner accepted launch")
	}
	if calls.Load() != 0 || !owner.ShutdownComplete() {
		t.Fatal("close-before-start acquired child")
	}
}
func TestSelectedChildLifetimeRepeatedStartCannotAcquireReplacement(t *testing.T) {
	request, child, start, _ := selectedChildFixture(t)
	var calls atomic.Int32
	owner := newSelectedChildOwner(context.Background(), request, func(ctx context.Context) (ownedchild.Child, error) { calls.Add(1); return start(ctx) }, func(context.Context, ownedchild.Ready) error { return nil })
	defer owner.Close(context.Background())
	if err := owner.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := owner.Start(context.Background()); err == nil {
		t.Fatal("duplicate activation accepted")
	}
	if calls.Load() != 1 || child.waitCalls.Load() > 1 {
		t.Fatal("duplicate activation acquired replacement")
	}
}
