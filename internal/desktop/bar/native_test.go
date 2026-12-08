package bar

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/bridge"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/windows"
	"testing"
)

type nativeFactory struct {
	queries, creates, closes int
	specs                    []windows.ViewSpec
	live                     []windows.Window
}

func (f *nativeFactory) Windows(context.Context) ([]windows.Window, error) {
	f.queries++
	return f.live, nil
}
func (f *nativeFactory) CreateView(_ context.Context, s windows.ViewSpec) error {
	f.creates++
	f.specs = append(f.specs, s)
	f.live = append(f.live, windows.Window{Label: s.Label})
	return nil
}
func (f *nativeFactory) Close(context.Context, string) error { f.closes++; return nil }

type fakePlatform struct {
	ops   []string
	binds int
}

func (p *fakePlatform) execute(_ context.Context, op string, _ any) (json.RawMessage, error) {
	p.ops = append(p.ops, op)
	switch op {
	case "exists", "visible":
		return json.RawMessage("false"), nil
	default:
		return json.RawMessage("null"), nil
	}
}
func (p *fakePlatform) bind(nativebridge.NativeView) error { p.binds++; return nil }
func (p *fakePlatform) close(context.Context) error        { p.ops = append(p.ops, "close"); return nil }
func TestUntouchedBackendCloseDoesNotQueryUnboundFactory(t *testing.T) {
	f := &nativeFactory{}
	p := &fakePlatform{}
	b := &Backend{options: NativeOptions{Factory: f}, platform: p}
	if err := b.Close(context.Background()); err != nil || f.queries != 0 {
		t.Fatal(err, f.queries)
	}
	if err := b.EnsurePanel(context.Background()); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
}
func TestBackendEnsuresRealHiddenBarRoleThenOwnsCleanup(t *testing.T) {
	f := &nativeFactory{}
	p := &fakePlatform{}
	b := &Backend{options: NativeOptions{Factory: f}, platform: p}
	ctx := context.Background()
	if err := b.EnsurePanel(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.EnsurePanel(ctx); err != nil {
		t.Fatal(err)
	}
	if f.creates != 1 || f.specs[0].Role != windows.RoleBar || f.specs[0].Visible || f.specs[0].URL != "wails://wails/index.html#/bar" {
		t.Fatal(f.specs)
	}
	if err := b.Close(ctx); err != nil || f.closes != 1 {
		t.Fatal(err, f.closes)
	}
	if err := b.Close(ctx); err != nil || f.closes != 1 {
		t.Fatal(err, f.closes)
	}
}
func TestBorrowedObservationRequiresLiveOwnedLease(t *testing.T) {
	b := &Backend{platform: &fakePlatform{}}
	if err := b.WithNativeState(context.Background(), func(nativebridge.NativeView) error { return nil }); !errors.Is(err, bridge.ErrUnavailable) {
		t.Fatal(err)
	}
}
