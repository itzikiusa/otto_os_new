//go:build darwin && cgo && otto_native_tray_constructor_probe

package tray

import (
	"context"
	"testing"
	"time"

	"otto/internal/desktop/windows"
)

// No Cocoa objects or NSApplication loop are created by these constructors.
// Cleanup must therefore finish without scheduling a factory inventory query.
func TestUntouchedNativeTrayCleanupBeforeWailsLoop(t *testing.T) {
	factory, err := windows.NewNative(windows.NativeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer factory.CloseBackend(context.Background())
	backend, err := NewNative(NativeOptions{Factory: factory, Events: &trayEventRecorder{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- backend.Close(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("untouched native tray cleanup waited on absent AppKit loop: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("untouched native tray cleanup did not return")
	}
}
