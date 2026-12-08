package bridge

import (
	"context"
	"errors"
	"testing"
)

type documentCapture struct {
	PaneService
	caller Caller
}

func (s *documentCapture) PaneState(_ context.Context, c Caller) (*PaneState, error) {
	s.caller = c
	return nil, nil
}
func TestFrameworkDocumentContextOwnedByActualNativeGeneration(t *testing.T) {
	s := &documentCapture{}
	tr := NewTransport(Services{Panes: s})
	g, err := tr.AttachView(42, View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	frame := NativeFrame{ViewID: 42, Generation: g, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
	if _, err = tr.Dispatch(context.Background(), frame, Request{Command: "pane_state"}); err != nil {
		t.Fatal(err)
	}
	old := s.caller
	ctx := old.DocumentContext()
	if ctx == nil || ctx.Err() != nil {
		t.Fatal("live original document has no live owned context")
	}
	if err = tr.ReparentView(42, g, "w2"); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("reparent canceled an unchanged document")
	}
	tr.DetachView(42, g)
	select {
	case <-ctx.Done():
	default:
		t.Fatal("native generation retirement did not synchronously cancel document")
	}
	if !errors.Is(ctx.Err(), context.Canceled) || old.Valid() {
		t.Fatal("retired document retained active authority")
	}
	next, err := tr.AttachView(42, View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	frame.Generation = next
	if _, err = tr.Dispatch(context.Background(), frame, Request{Command: "pane_state"}); err != nil {
		t.Fatal(err)
	}
	current := s.caller.DocumentContext()
	if current == ctx || current.Err() != nil || next == g {
		t.Fatal("new generation reused retired document context")
	}
	tr.DetachView(42, g)
	if current.Err() != nil {
		t.Fatal("stale revoke canceled the new generation")
	}
	tr.DetachView(42, next)
	if !errors.Is(current.Err(), context.Canceled) {
		t.Fatal("current document retirement did not cancel")
	}
}
func TestFrameworkZeroCallerHasNoLiveDocumentContext(t *testing.T) {
	var caller Caller
	ctx := caller.DocumentContext()
	if ctx == nil || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("unminted Caller created a live document context")
	}
}
