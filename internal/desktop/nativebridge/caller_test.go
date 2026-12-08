package nativebridge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"unsafe"

	"otto/internal/desktop/bridge"
)

type callerCapture struct {
	bridge.PaneService
	caller bridge.Caller
}

func (c *callerCapture) PaneState(_ context.Context, caller bridge.Caller) (*bridge.PaneState, error) {
	c.caller = caller
	return nil, nil
}

type callerDriver struct {
	view   NativeView
	remote bool
	calls  int
}

func (d *callerDriver) attach(bridge.EventTarget, string, string, NativeView) error { return nil }
func (d *callerDriver) respond(bridge.EventTarget, Response)                        {}
func (d *callerDriver) deliver(context.Context, bridge.EventTarget, string, json.RawMessage) error {
	return nil
}
func (d *callerDriver) detach(bridge.EventTarget)   {}
func (d *callerDriver) close(context.Context) error { return nil }

// Test driver models platform decisions; the separate actual Wails fixture
// must prove real AppKit thread/view identity and reparenting, not this fake.
func (d *callerDriver) withCaller(ctx context.Context, _ bridge.Caller, fn func(NativeView) error) error {
	d.calls++
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.remote {
		return bridge.ErrUnauthorized
	}
	return fn(d.view)
}

// This portable fixture's callback is synchronous; its actual return is the
// dispatch acknowledgment. It deliberately still has no joined-mode method.
func (d *callerDriver) withCallerAccepted(ctx context.Context, caller bridge.Caller, fn func(NativeView) error, _ bool, acknowledge func()) error {
	defer acknowledge()
	return d.withCaller(ctx, caller, fn)
}
func captured(t *testing.T, driver *callerDriver) (*Host, bridge.Caller) {
	t.Helper()
	capture := &callerCapture{}
	host := newHost(bridge.Services{Panes: capture}, nil)
	host.driver = driver
	target, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.transport.Dispatch(context.Background(), bridge.NativeFrame{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}, bridge.Request{Command: "pane_state"})
	if err != nil {
		t.Fatal(err)
	}
	return host, capture.caller
}
func TestWithNativeCallerRejectsForeignStaleCanceledAndRemoteBeforeEffect(t *testing.T) {
	driver := &callerDriver{}
	host, caller := captured(t, driver)
	effect := func(NativeView) error { t.Fatal("unauthorized native effect executed"); return nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := host.WithNativeCaller(ctx, caller, effect); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	other, _ := captured(t, &callerDriver{})
	if err := other.WithNativeCaller(context.Background(), caller, effect); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("foreign Host accepted caller with same label/id/generation: %v", err)
	}
	driver.remote = true
	if err := host.WithNativeCaller(context.Background(), caller, effect); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal(err)
	}
	driver.remote = false
	host.revoke(1, caller.Generation())
	if err := host.WithNativeCaller(context.Background(), caller, effect); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal(err)
	}
}
func TestWithNativeCallerUsesCurrentReparentedWindowAndNoRegistryLockAcrossCallback(t *testing.T) {
	oldWindow, newWindow, view := new(byte), new(byte), new(byte)
	driver := &callerDriver{view: NativeView{Window: unsafe.Pointer(oldWindow), WebView: unsafe.Pointer(view)}}
	host, caller := captured(t, driver)
	driver.view.Window = unsafe.Pointer(newWindow)
	sentinel := errors.New("native operation failed")
	err := host.WithNativeCaller(context.Background(), caller, func(actual NativeView) error {
		if actual.Window != unsafe.Pointer(newWindow) || actual.WebView != unsafe.Pointer(view) {
			t.Fatal("native resolver used stale window")
		}
		if _, err := host.contextFor(bridge.EventTarget{ViewID: 1, Generation: caller.Generation()}); err != nil {
			t.Fatal(err)
		}
		return sentinel
	})
	if err != sentinel {
		t.Fatalf("native callback error replaced: %v", err)
	}
}

func TestOwnerWindowSurvivesReloadAndRemoteReturn(t *testing.T) {
	provider := &callerCapture{}
	host := newHost(bridge.Services{Panes: provider}, nil)
	if _, err := host.register(1, "main", "wails://wails"); err != nil {
		t.Fatal(err)
	}
	target, err := host.CurrentTarget(1)
	if err != nil {
		t.Fatal(err)
	}
	if err = host.Reparented(target, "otto-pane-window-main"); err != nil {
		t.Fatal(err)
	}
	target, err = host.documentReady(NativeMessage{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	assertOwner := func() {
		t.Helper()
		_, err := host.transport.Dispatch(context.Background(), bridge.NativeFrame{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}, bridge.Request{Command: "pane_state"})
		if err != nil {
			t.Fatal(err)
		}
		if provider.caller.WindowLabel() != "otto-pane-window-main" {
			t.Fatalf("reload lost native owner: %s", provider.caller.WindowLabel())
		}
	}
	assertOwner()
	if err = host.revoke(1, target.Generation); err != nil {
		t.Fatal(err)
	}
	target, err = host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	assertOwner()
}

func TestNativeMoveBetweenDocumentsPreservesOwnerWithoutRestoringAuthority(t *testing.T) {
	host, caller := captured(t, &callerDriver{})
	old := caller.NativeTarget()
	if err := host.revoke(old.ViewID, old.Generation); err != nil {
		t.Fatal(err)
	}
	if err := host.ReparentNativeView(old.ViewID, "otto-pane-window-main"); err != nil {
		t.Fatal(err)
	}
	if _, err := host.CurrentTarget(old.ViewID); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("native move restored revoked document authority")
	}
	if caller.Valid() {
		t.Fatal("native move revived stale caller")
	}
	if err := host.Reparented(old, "main"); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("stale document move accepted")
	}
	target, err := host.register(old.ViewID, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	if host.windowOwners[old.ViewID] != "otto-pane-window-main" {
		t.Fatal("native owner lost across fresh bootstrap")
	}
	if err = host.Detach(target); err != nil {
		t.Fatal(err)
	}
	if err = host.ReparentNativeView(old.ViewID, "main"); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("destroyed native view accepted move")
	}
}
