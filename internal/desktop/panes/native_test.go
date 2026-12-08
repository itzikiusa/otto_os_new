package panes

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"testing"
)

func TestNativeBackendRequiresExplicitBridgeAndHandles(t *testing.T) {
	backend, err := NewNative(NativeOptions{})
	if err != nil {
		if !errors.Is(err, nativebridge.ErrPlatform) {
			t.Fatal(err)
		}
		return
	}
	defer backend.Close(context.Background())
	if err = backend.BindHost("main", nativebridge.NativeView{}); err == nil {
		t.Fatal("accepted absent native handles")
	}
	if err = backend.CreateChild(context.Background(), ChildSpec{Host: "main", Child: "otto-pane-main", Route: "home", Bounds: bridge.Bounds{Width: 100, Height: 100}}); err == nil {
		t.Fatal("created privileged view without explicit native host/bridge")
	}
}

func TestQuittingIntentBypassesPaneCloseInterception(t *testing.T) {
	service := New(nil, nil)
	service.put(pair{Host: "main", Child: "otto-pane-main", Mode: bridge.Side})
	backend := &Backend{service: service}
	if !backend.closeRequested("otto-pane-window-main") {
		t.Fatal("ordinary companion close bypassed return interception")
	}
	backend.MarkQuitting()
	if backend.closeRequested("otto-pane-window-main") {
		t.Fatal("quitting still intercepted companion close")
	}
	if backend.closeRequested("main") {
		t.Fatal("quitting still intercepted host close")
	}
}

func TestFocusedWindowUsesNativeOperationAndPreservesErrors(t *testing.T) {
	platform := &focusPlatform{result: []byte(`"otto-pane-window-main"`)}
	backend := &Backend{platform: platform}
	label, err := backend.FocusedWindow(context.Background())
	if err != nil || label != "otto-pane-window-main" || platform.operation != "focused-window" {
		t.Fatalf("focus %q %v operation %q", label, err, platform.operation)
	}
	platform.result = []byte(`null`)
	label, err = backend.FocusedWindow(context.Background())
	if err != nil || label != "" {
		t.Fatalf("no focused owned window: %q %v", label, err)
	}
	platform.failure = errors.New("native owner closed")
	if _, err = backend.FocusedWindow(context.Background()); err == nil {
		t.Fatal("closed provider manufactured focus")
	}
}
