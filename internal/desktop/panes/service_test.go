package panes

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"

	"otto/internal/desktop/bridge"
)

type recordingNative struct {
	mu      sync.Mutex
	calls   []string
	fail    map[string]error
	windows map[string]WindowSnapshot
	parents map[string]string
	create  func(ChildSpec) error
	close   func(string) error
}

func (n *recordingNative) call(name string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, name)
	return n.fail[name]
}
func (n *recordingNative) CreateChild(_ context.Context, s ChildSpec) error {
	if err := n.call("create-child"); err != nil {
		return err
	}
	n.parents[s.Host] = s.Host
	if n.create != nil {
		return n.create(s)
	}
	return nil
}
func (n *recordingNative) Layout(_ context.Context, s ChildLayout) error { return n.call("layout") }
func (n *recordingNative) Snapshot(_ context.Context, label string) (WindowSnapshot, error) {
	if err := n.call("snapshot:" + label); err != nil {
		return WindowSnapshot{}, err
	}
	value, ok := n.windows[label]
	if !ok {
		return WindowSnapshot{}, errors.New("Pane host is closed")
	}
	return value, nil
}
func (n *recordingNative) CreateCompanion(_ context.Context, host string) error {
	if err := n.call("create-companion"); err != nil {
		return err
	}
	n.windows[companion(host)] = WindowSnapshot{Scale: 2, Frame: Frame{Width: 900, Height: 680}}
	return nil
}
func (n *recordingNative) Reparent(_ context.Context, host, target string) error {
	if err := n.call("reparent:" + target); err != nil {
		return err
	}
	n.parents[host] = target
	return nil
}
func (n *recordingNative) PreparePrimary(_ context.Context, host string) error {
	return n.call("prepare-primary")
}
func (n *recordingNative) Fit(_ context.Context, label string, frame Frame) error {
	if err := n.call("fit:" + label); err != nil {
		return err
	}
	value := n.windows[label]
	value.Frame = frame
	n.windows[label] = value
	return nil
}
func (n *recordingNative) RestoreHost(_ context.Context, host string, s WindowSnapshot) error {
	if err := n.call("restore-host"); err != nil {
		return err
	}
	n.windows[host] = s
	return nil
}
func (n *recordingNative) WindowAction(_ context.Context, label, action string, monitor *uint64) error {
	if err := n.call("action:" + action); err != nil {
		return err
	}
	s := n.windows[label]
	switch action {
	case "top-on":
		s.AlwaysOnTop = true
	case "top-off":
		s.AlwaysOnTop = false
	case "fullscreen-off":
		s.Fullscreen = false
	case "toggle-fullscreen":
		s.Fullscreen = !s.Fullscreen
	case "maximize":
		s.Fullscreen = false
		s.Maximized = !s.Maximized
	case "move-display":
		if monitor == nil {
			return errors.New("Choose a display")
		}
		if *monitor != 0 {
			return errors.New("Display is no longer connected")
		}
	default:
		return errors.New("Unknown pane window action")
	}
	n.windows[label] = s
	return nil
}
func (n *recordingNative) Show(_ context.Context, label string) error { return n.call("show:" + label) }
func (n *recordingNative) Focus(_ context.Context, label string) error {
	return n.call("focus:" + label)
}
func (n *recordingNative) DestroyCompanion(_ context.Context, host string) error {
	if err := n.call("destroy-companion"); err != nil {
		return err
	}
	delete(n.windows, companion(host))
	return nil
}
func (n *recordingNative) CloseChild(_ context.Context, host string) error {
	if err := n.call("close-child"); err != nil {
		return err
	}
	delete(n.parents, host)
	if n.close != nil {
		return n.close(host)
	}
	return nil
}
func (n *recordingNative) Monitors(_ context.Context, label string) ([]bridge.PaneMonitor, error) {
	if err := n.call("monitors:" + label); err != nil {
		return nil, err
	}
	return []bridge.PaneMonitor{{ID: 0, Name: "Display 1", Current: true}}, nil
}

type receivedEvent struct {
	target bridge.EventTarget
	name   string
	value  json.RawMessage
}
type eventLog struct{ events []receivedEvent }

func (l *eventLog) Deliver(_ context.Context, target bridge.EventTarget, name string, value json.RawMessage) error {
	l.events = append(l.events, receivedEvent{target, name, append(json.RawMessage{}, value...)})
	return nil
}
func fixture(t *testing.T) (*Service, *recordingNative, *bridge.Transport, bridge.NativeFrame, *eventLog) {
	t.Helper()
	native := &recordingNative{fail: map[string]error{}, windows: map[string]WindowSnapshot{"main": {Scale: 2, Frame: Frame{X: 10, Y: 20, Width: 1100, Height: 800}, AlwaysOnTop: true}}, parents: map[string]string{}}
	service := New(native, nil)
	transport := bridge.NewTransport(bridge.Services{Panes: service})
	gen, err := transport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	frame := bridge.NativeFrame{ViewID: 1, Generation: gen, MainFrame: true, URL: "wails://wails/index.html#/agents", Origin: "wails://wails"}
	log := &eventLog{}
	events := bridge.NewEventRouter(transport, log)
	service.SetEvents(events)
	native.create = func(s ChildSpec) error {
		_, err := transport.AttachView(2, bridge.View{Label: s.Child, Origin: "wails://wails", WindowLabel: s.Host})
		if err != nil {
			return err
		}
		return events.SetPaneOwner(s.Host, s.Child)
	}
	native.close = func(host string) error { transport.DetachView(2, gen+1); return nil }
	return service, native, transport, frame, log
}
func invoke(t *testing.T, tr *bridge.Transport, frame bridge.NativeFrame, command, args string) json.RawMessage {
	t.Helper()
	value, err := tr.Dispatch(context.Background(), frame, bridge.Request{Command: command, Args: json.RawMessage(args)})
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	return value
}
func state(t *testing.T, raw json.RawMessage) bridge.PaneState {
	t.Helper()
	var value bridge.PaneState
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

const openArgs = `{"route":"agents/session","bounds":{"x":20,"y":40,"width":420,"height":600}}`

func TestOpenOwnershipBoundsExistingPairAndState(t *testing.T) {
	_, native, tr, frame, _ := fixture(t)
	got := state(t, invoke(t, tr, frame, "pane_open", openArgs))
	if got.Host != "main" || got.Child != "otto-pane-main" || got.Mode != bridge.Attached || !got.Visible {
		t.Fatal(got)
	}
	invoke(t, tr, frame, "pane_open", openArgs)
	count := 0
	for _, call := range native.calls {
		if call == "create-child" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("duplicate child documents: %v", native.calls)
	}
	if _, err := tr.Dispatch(context.Background(), frame, bridge.Request{Command: "pane_open", Args: json.RawMessage(`{"route":"room/secret","bounds":{"x":0,"y":0,"width":1,"height":1}}`)}); err == nil || err.Error() != "Invalid pane route" {
		t.Fatalf("guest route accepted: %v", err)
	}
	if _, err := tr.Dispatch(context.Background(), frame, bridge.Request{Command: "pane_layout", Args: json.RawMessage(`{"bounds":{"x":-1,"y":0,"width":10,"height":10},"visible":true}`)}); err == nil || err.Error() != "Invalid pane bounds" {
		t.Fatalf("negative bounds: %v", err)
	}
}
func TestDetachReturnPreservesChildAndStoredAttachedVisibility(t *testing.T) {
	_, native, tr, frame, _ := fixture(t)
	invoke(t, tr, frame, "pane_open", openArgs)
	detached := state(t, invoke(t, tr, frame, "pane_detach", `{"pane":"side"}`))
	if detached.Mode != bridge.Side || native.parents["main"] != companion("main") {
		t.Fatal(detached, native.parents)
	}
	invoke(t, tr, frame, "pane_layout", `{"bounds":{"x":30,"y":40,"width":500,"height":500},"visible":false}`)
	detached = state(t, invoke(t, tr, frame, "pane_state", `{}`))
	if !detached.Visible {
		t.Fatal("detached native pane hidden by attached visibility")
	}
	attached := state(t, invoke(t, tr, frame, "pane_return", `{}`))
	if attached.Mode != bridge.Attached || attached.Visible || attached.AlwaysOnTop || native.parents["main"] != "main" {
		t.Fatal(attached, native.parents)
	}
	creates := 0
	for _, call := range native.calls {
		if call == "create-child" {
			creates++
		}
	}
	if creates != 1 {
		t.Fatal("detach/return recreated child")
	}
}
func TestPrimaryDetachAndWindowActionsRestoreSnapshot(t *testing.T) {
	service, native, tr, frame, _ := fixture(t)
	original := native.windows["main"]
	invoke(t, tr, frame, "pane_open", openArgs)
	invoke(t, tr, frame, "pane_detach", `{"pane":"primary"}`)
	if saved, ok := service.OriginalFrame("main"); !ok || saved != original {
		t.Fatalf("quit snapshot changed: %#v %v", saved, ok)
	}
	invoke(t, tr, frame, "pane_window_action", `{"action":"toggle-top"}`)
	fullscreen := state(t, invoke(t, tr, frame, "pane_window_action", `{"action":"toggle-fullscreen"}`))
	if !fullscreen.Fullscreen {
		t.Fatal(fullscreen)
	}
	monitors := invoke(t, tr, frame, "pane_monitors", `{}`)
	if string(monitors) != `[{"id":0,"name":"Display 1","current":true}]` {
		t.Fatal(string(monitors))
	}
	invoke(t, tr, frame, "pane_window_action", `{"action":"move-display","monitor":0}`)
	invoke(t, tr, frame, "pane_return", `{}`)
	if !reflect.DeepEqual(native.windows["main"], original) {
		t.Fatalf("original host not restored: %#v", native.windows["main"])
	}
}
func TestDetachFailureRollsBackAndRetainsRecoveryError(t *testing.T) {
	_, native, tr, frame, _ := fixture(t)
	invoke(t, tr, frame, "pane_open", openArgs)
	native.fail["reparent:"+companion("main")] = errors.New("move failed")
	_, err := tr.Dispatch(context.Background(), frame, bridge.Request{Command: "pane_detach", Args: json.RawMessage(`{"pane":"side"}`)})
	if err == nil || err.Error() != "move failed" {
		t.Fatal(err)
	}
	got := state(t, invoke(t, tr, frame, "pane_state", `{}`))
	if got.Mode != bridge.Attached || native.parents["main"] != "main" {
		t.Fatal(got, native.parents)
	}
	native.fail["restore-host"] = errors.New("restore failed")
	_, err = tr.Dispatch(context.Background(), frame, bridge.Request{Command: "pane_detach", Args: json.RawMessage(`{"pane":"side"}`)})
	if err == nil || err.Error() != "move failed; return failed: restore failed" {
		t.Fatal(err)
	}
}
func TestHostOnlyCloseAndRelayDirections(t *testing.T) {
	_, _, tr, host, log := fixture(t)
	invoke(t, tr, host, "pane_open", openArgs)
	guest := host
	guest.ViewID = 2
	guest.Generation++
	if _, err := tr.Dispatch(context.Background(), guest, bridge.Request{Command: "pane_close"}); err == nil || err.Error() != "This pane action belongs to its host" {
		t.Fatalf("guest closed pane: %v", err)
	}
	invoke(t, tr, guest, "pane_to_host", `{"message":{"ns":"otto-side","type":"focus"}}`)
	invoke(t, tr, host, "pane_to_guest", `{"message":{"ns":"otto-side","type":"host","primary":"agents","padTraffic":false}}`)
	invoke(t, tr, host, "pane_close", `{}`)
	if last := log.events[len(log.events)-1]; last.name != "otto://pane-state" || string(last.value) != "null" || last.target.ViewID != 1 {
		t.Fatalf("close did not emit host-only null: %#v", last)
	}
	if string(invoke(t, tr, host, "pane_state", `{}`)) != "null" {
		t.Fatal("closed pane retained state")
	}
}
