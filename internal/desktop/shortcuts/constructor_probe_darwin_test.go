//go:build darwin && cgo && otto_native_shortcuts_constructor_probe

package shortcuts

import (
	"context"
	"testing"
)

func TestUntouchedNativeShortcutCleanupBeforeWailsLoop(t *testing.T) {
	b, err := NewNative(NativeOptions{Event: func(Event) {}})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
}
