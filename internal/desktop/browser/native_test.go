package browser

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"testing"
)

type queuedResolver struct {
	before func()
	calls  int
	last   bridge.Caller
}

func (r *queuedResolver) WithNativeCaller(ctx context.Context, c bridge.Caller, fn func(nativebridge.NativeView) error) error {
	r.calls++
	r.last = c
	if r.before != nil {
		r.before()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.Valid() {
		return bridge.ErrUnauthorized
	}
	return fn(nativebridge.NativeView{})
}

type backendPlatform struct {
	owners   []string
	commands []Command
	closed   int
}

func (p *backendPlatform) execute(_ context.Context, _ nativebridge.NativeView, owner string, c Command) (json.RawMessage, error) {
	p.owners = append(p.owners, owner)
	p.commands = append(p.commands, c)
	return json.RawMessage(`true`), nil
}
func (p *backendPlatform) evaluate(_ context.Context, _ nativebridge.NativeView, owner, id, js string) (PendingEval, error) {
	p.owners = append(p.owners, owner)
	ch := make(chan EvalResult, 1)
	ch <- EvalResult{Value: `1`}
	return PendingEval{Result: ch}, nil
}
func (p *backendPlatform) observe(_ context.Context, _ nativebridge.NativeView, _ string, _ string, fn func(nativebridge.NativeView) error) error {
	return fn(nativebridge.NativeView{})
}
func (p *backendPlatform) close(context.Context) error { p.closed++; return nil }
func TestNativeBackendRechecksQueuedOwnerAndRevocation(t *testing.T) {
	r := &queuedResolver{}
	p := &backendPlatform{}
	b := &Backend{options: NativeOptions{Resolver: r}, platform: p}
	tr, f := transport(t, b)
	r.before = func() {
		if err := tr.ReparentView(f.ViewID, f.Generation, "otto-pane-window-main"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := invoke(t, tr, f, "browser_hide_all", `{}`); err != nil {
		t.Fatal(err)
	}
	if len(p.owners) != 1 || p.owners[0] != "otto-pane-window-main" {
		t.Fatal(p.owners)
	}
	r.before = func() { tr.DetachView(f.ViewID, f.Generation) }
	if _, err := invoke(t, tr, f, "browser_close_all", `{}`); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal(err)
	}
	if len(p.commands) != 1 {
		t.Fatal(p.commands)
	}
}
func TestNativeBackendCancellationCloseAndBorrowedObservation(t *testing.T) {
	r := &queuedResolver{}
	p := &backendPlatform{}
	b := &Backend{options: NativeOptions{Resolver: r}, platform: p}
	tr, f := transport(t, b)
	r.before = func() {
		if err := b.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := invoke(t, tr, f, "browser_open", `{"id":"tab","url":"about:blank","x":0,"y":0,"width":1,"height":1}`); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
	if len(p.commands) != 0 || p.closed != 1 {
		t.Fatal(p)
	}
	if err := b.Close(context.Background()); err != nil || p.closed != 1 {
		t.Fatal(err, p.closed)
	}
	if _, err := NewNative(NativeOptions{}); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestBorrowedObservationChecksCancellationAndSameDocumentLease(t *testing.T) {
	r := &queuedResolver{}
	p := &backendPlatform{}
	b := &Backend{options: NativeOptions{Resolver: r}, platform: p}
	tr, f := transport(t, b)
	if _, err := invoke(t, tr, f, "browser_hide_all", `{}`); err != nil {
		t.Fatal(err)
	}
	called := 0
	if err := b.WithNativeTab(context.Background(), r.last, "a", func(nativebridge.NativeView) error { called++; return nil }); err != nil || called != 1 {
		t.Fatal(err, called)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	before := r.calls
	if err := b.WithNativeTab(ctx, r.last, "a", func(nativebridge.NativeView) error { called++; return nil }); !errors.Is(err, context.Canceled) || called != 1 || r.calls != before {
		t.Fatal(err, called, r.calls)
	}
	tr.DetachView(f.ViewID, f.Generation)
	if err := b.WithNativeTab(context.Background(), r.last, "a", func(nativebridge.NativeView) error { called++; return nil }); !errors.Is(err, bridge.ErrUnauthorized) || called != 1 {
		t.Fatal(err, called)
	}
}
