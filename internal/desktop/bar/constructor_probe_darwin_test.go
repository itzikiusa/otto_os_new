//go:build darwin && cgo && otto_native_bar_constructor_probe

package bar

import (
	"context"
	"testing"
)

func TestUntouchedNativeBarCleanupBeforeWailsLoop(t *testing.T) {
	f := &nativeFactory{}
	b, err := NewNative(NativeOptions{Factory: f})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Close(context.Background()); err != nil || f.queries != 0 {
		t.Fatal(err, f.queries)
	}
}
