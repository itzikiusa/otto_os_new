package shortcuts

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"testing"
	"time"
)

type registryPlatform struct {
	operations []string
	closed     int
}

func (p *registryPlatform) execute(_ context.Context, op string, _ any) (json.RawMessage, error) {
	p.operations = append(p.operations, op)
	if op == "register" {
		return json.RawMessage("7"), nil
	}
	return json.RawMessage("null"), nil
}
func (p *registryPlatform) close(context.Context) error { p.closed++; return nil }
func TestNativeOwnerCloseRevokesFutureRegistrations(t *testing.T) {
	p := &registryPlatform{}
	b := &Backend{options: NativeOptions{Event: func(Event) {}}, platform: p, active: map[HotKey]uint64{}, identities: map[uint64]HotKey{}, effect: make(chan struct{}, 1)}
	ctx := context.Background()
	if err := b.Register(ctx, key("Cmd+F18")); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(ctx); err != nil {
		t.Fatal(err)
	}
	before := len(p.operations)
	if err := b.Register(ctx, key("Cmd+F19")); !errors.Is(err, bridge.ErrUnavailable) || len(p.operations) != before {
		t.Fatal(err, p.operations)
	}
	if err := b.Close(ctx); err != nil || p.closed != 1 {
		t.Fatal(err, p.closed)
	}
}

func TestNativePressReleaseCallbacksKeepSourceOrder(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	released := make(chan struct{}, 1)
	h := key("Ctrl+F19")
	b := &Backend{options: NativeOptions{Event: func(event Event) {
		if event.Pressed {
			close(started)
			<-release
		} else {
			released <- struct{}{}
		}
	}}, identities: map[uint64]HotKey{7: h}, active: map[HotKey]uint64{h: 7}}
	b.deliver(7, true)
	<-started
	b.deliver(7, false)
	select {
	case <-released:
		close(release)
		t.Fatal("release overtook held press callback")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("release callback missing")
	}
}
