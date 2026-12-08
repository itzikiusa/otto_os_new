package windows

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/desktop/nativebridge"
	"testing"
	"time"
)

func TestNativeFactoryUnavailableOrUnboundCleanupNeedsNoAppKitLoop(t *testing.T) {
	factory, err := NewNative(NativeOptions{})
	if errors.Is(err, nativebridge.ErrPlatform) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		done <- factory.CloseBackend(ctx)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("unbound factory cleanup waited on absent AppKit loop")
	}
	if _, err := factory.Windows(context.Background()); err == nil {
		t.Fatal("closed unbound native owner reports fake live set")
	}
}

type stubZoomPlatform struct {
	factors []float64
	labels  []string
}

func (s *stubZoomPlatform) bind(nativebridge.NativeView) error { return nil }
func (s *stubZoomPlatform) execute(_ context.Context, op string, args any) (json.RawMessage, error) {
	if op != "set-zoom" {
		return nil, errors.New("unexpected op: " + op)
	}
	m, ok := args.(map[string]any)
	if !ok {
		return nil, errors.New("expected map args")
	}
	s.labels = append(s.labels, m["label"].(string))
	s.factors = append(s.factors, m["factor"].(float64))
	return nil, nil
}
func (s *stubZoomPlatform) close(context.Context) error { return nil }

func TestFactorySetZoomClampsFactorBounds(t *testing.T) {
	p := &stubZoomPlatform{}
	f := &Factory{platform: p}
	for _, in := range []float64{0.1, 0.6, 1.3, 2.0, 4.5} {
		if err := f.SetZoom(context.Background(), "main", in); err != nil {
			t.Fatalf("SetZoom(%v) failed: %v", in, err)
		}
	}
	want := []float64{0.6, 0.6, 1.3, 2.0, 2.0}
	if len(p.factors) != len(want) {
		t.Fatalf("recorded %d factors, want %d", len(p.factors), len(want))
	}
	for i := range want {
		if p.factors[i] != want[i] || p.labels[i] != "main" {
			t.Fatalf("index %d: got (%q, %v), want (\"main\", %v)", i, p.labels[i], p.factors[i], want[i])
		}
	}
}
