package nativebridge

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"sync"
	"testing"
	"time"
)

type backgroundOwnerFixture struct {
	mu                                sync.Mutex
	target                            bridge.EventTarget
	binds, revokes, snapshots, closes int
	closing                           chan struct{}
	release                           chan struct{}
	once                              sync.Once
}

func (o *backgroundOwnerFixture) Bind(_ context.Context, target bridge.EventTarget) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.target = target
	o.binds++
	return nil
}
func (o *backgroundOwnerFixture) Revoke(target bridge.EventTarget) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if target == o.target {
		o.target = bridge.EventTarget{}
		o.revokes++
	}
}
func (o *backgroundOwnerFixture) Snapshot(target bridge.EventTarget) (bridge.WindowBackgroundState, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.snapshots++
	if target != o.target || target.ViewID == 0 {
		return bridge.WindowBackgroundState{}, bridge.ErrUnavailable
	}
	return bridge.WindowBackgroundState{Visible: true, Revision: 1}, nil
}
func (o *backgroundOwnerFixture) Close(ctx context.Context) error {
	o.mu.Lock()
	o.closes++
	o.mu.Unlock()
	if o.closing != nil {
		o.once.Do(func() { close(o.closing) })
	}
	if o.release != nil {
		select {
		case <-o.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

type backgroundLifecycleDriver struct {
	callerDriver
	mu     sync.Mutex
	main   bool
	closed int
}

func (d *backgroundLifecycleDriver) nativeMainThread() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.main
}
func (d *backgroundLifecycleDriver) close(context.Context) error {
	d.mu.Lock()
	d.closed++
	d.mu.Unlock()
	return nil
}
func backgroundHost(t *testing.T) (*Host, bridge.EventTarget, NativeMessage, *backgroundLifecycleDriver) {
	t.Helper()
	driver := &backgroundLifecycleDriver{}
	host := newHost(bridge.Services{}, driver)
	target, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	frame := NativeMessage{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html#/desktop", Origin: "wails://wails"}
	return host, target, frame, driver
}
func backgroundRequest(host *Host, frame NativeMessage) Response {
	return host.request(context.Background(), frame, json.RawMessage(`{"id":"bg","command":"window_background_state","args":{}}`))
}

func TestHostBackgroundSnapshotRebindsBeforeNewDocumentBecomesReady(t *testing.T) {
	host, target, frame, _ := backgroundHost(t)
	owner := &backgroundOwnerFixture{}
	if err := host.InstallPrimaryBackground(context.Background(), target, owner); err != nil {
		t.Fatal(err)
	}
	first := backgroundRequest(host, frame)
	if first.Error != nil {
		t.Fatalf("actual Host read failed: %v", *first.Error)
	}
	var state bridge.WindowBackgroundState
	if err := json.Unmarshal(first.Result, &state); err != nil || !state.Visible || state.Revision != 1 {
		t.Fatalf("bad initial snapshot %s %v", first.Result, err)
	}
	replacement, err := host.documentReady(frame)
	if err != nil {
		t.Fatal(err)
	}
	if old := backgroundRequest(host, frame); old.Error == nil {
		t.Fatal("old generation read replacement status")
	}
	frame.Generation = replacement.Generation
	if result := backgroundRequest(host, frame); result.Error != nil {
		t.Fatalf("new document ready before snapshot bind: %s", *result.Error)
	}
	owner.mu.Lock()
	binds, revokes, current := owner.binds, owner.revokes, owner.target
	owner.mu.Unlock()
	if binds != 2 || revokes != 1 || current != replacement {
		t.Fatalf("generation lifecycle binds%d revokes%d target%#v", binds, revokes, current)
	}
	if err := host.Events().WindowBackgroundState(context.Background(), target, state); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("old callback reached new document: %v", err)
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestHostBackgroundRevokeAndRegisterCannotResurrectOldSnapshot(t *testing.T) {
	host, target, _, _ := backgroundHost(t)
	owner := &backgroundOwnerFixture{}
	if err := host.InstallPrimaryBackground(context.Background(), target, owner); err != nil {
		t.Fatal(err)
	}
	if err := host.revoke(target.ViewID, target.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Snapshot(target); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal("revoked document retains native snapshot")
	}
	replacement, err := host.register(target.ViewID, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	owner.mu.Lock()
	current, binds := owner.target, owner.binds
	owner.mu.Unlock()
	if current != replacement || binds != 2 {
		t.Fatalf("bootstrap register did not rebind native owner: %#v %d", current, binds)
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestHostBackgroundRejectsOtherRolesForeignCallersAndMissingOwner(t *testing.T) {
	host, target, frame, _ := backgroundHost(t)
	if result := backgroundRequest(host, frame); result.Error == nil {
		t.Fatal("missing native owner fabricated status")
	}
	other, err := host.register(2, "otto-bar", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	owner := &backgroundOwnerFixture{}
	if err := host.InstallPrimaryBackground(context.Background(), other, owner); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("bar installed primary owner: %v", err)
	}
	if owner.binds != 0 {
		t.Fatal("unauthorized owner entered native source")
	}
	if err := host.InstallPrimaryBackground(context.Background(), target, owner); err != nil {
		t.Fatal(err)
	}
	foreign, caller := captured(t, &callerDriver{})
	if _, err := host.ReadWindowBackgroundState(context.Background(), caller); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("foreign transport caller read primary status: %v", err)
	}
	if err := foreign.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestHostBackgroundCloseJoinsBeforeNativeDriverRelease(t *testing.T) {
	host, target, _, driver := backgroundHost(t)
	owner := &backgroundOwnerFixture{closing: make(chan struct{}), release: make(chan struct{})}
	if err := host.InstallPrimaryBackground(context.Background(), target, owner); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- host.Close(context.Background()) }()
	select {
	case <-owner.closing:
	case <-time.After(time.Second):
		t.Fatal("Host did not close native observer owner")
	}
	driver.mu.Lock()
	closed := driver.closed
	driver.mu.Unlock()
	if closed != 0 {
		t.Fatal("driver released view before observer/delivery joined")
	}
	close(owner.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("Host close did not join")
	}
	driver.mu.Lock()
	closed = driver.closed
	driver.mu.Unlock()
	if closed != 1 {
		t.Fatalf("driver close count %d", closed)
	}
}

func TestHostBackgroundMainThreadCloseRetainsOwnerForOffMainRetry(t *testing.T) {
	host, target, _, driver := backgroundHost(t)
	owner := &backgroundOwnerFixture{}
	if err := host.InstallPrimaryBackground(context.Background(), target, owner); err != nil {
		t.Fatal(err)
	}
	driver.mu.Lock()
	driver.main = true
	driver.mu.Unlock()
	if err := host.Close(context.Background()); !errors.Is(err, ErrNativeCallbackPending) {
		t.Fatalf("main thread waited/released observer: %v", err)
	}
	owner.mu.Lock()
	closes := owner.closes
	owner.mu.Unlock()
	driver.mu.Lock()
	closed := driver.closed
	driver.main = false
	driver.mu.Unlock()
	if closes != 0 || closed != 0 {
		t.Fatal("main-thread close entered blocking join or released driver")
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
