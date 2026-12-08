package browser

import (
	"context"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"testing"
	"time"
)

type constructorEvents struct{}

func (constructorEvents) BrowserURL(context.Context, string, string, string) error { return nil }
func (constructorEvents) BrowserNewTab(context.Context, string, string) error      { return nil }
func TestNativeConstructorUntouchedCloseNeedsNoAppKitLoop(t *testing.T) {
	b, err := NewNative(NativeOptions{Resolver: &queuedResolver{}, Events: constructorEvents{}})
	if errors.Is(err, nativebridge.ErrPlatform) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err = b.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Has(ctx, bridge.Caller{}, "unused"); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
}
