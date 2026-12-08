package nativebridge

import (
	"context"
	"encoding/json"
	"testing"

	"otto/internal/desktop/bridge"
)

type statusHostOwnership interface{ OwnsCaller(bridge.Caller) bool }

func requireStatusHostOwnership(t *testing.T, host *Host) statusHostOwnership {
	t.Helper()
	owner, ok := any(host).(statusHostOwnership)
	if !ok {
		t.Fatal("actual Host lacks nonblocking status ownership capability")
	}
	return owner
}

func TestStatusHostOwnershipUsesActualRegisteredCurrentTransportWithoutNativeDispatch(t *testing.T) {
	driver := &callerDriver{}
	host, caller := captured(t, driver)
	t.Cleanup(func() {
		if err := host.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	owner := requireStatusHostOwnership(t, host)
	if !owner.OwnsCaller(caller) {
		t.Fatal("actual registered current caller refused")
	}
	foreign, foreignCaller := captured(t, &callerDriver{})
	t.Cleanup(func() {
		if err := foreign.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if foreignCaller.NativeTarget() != caller.NativeTarget() {
		t.Fatal("fixture must exercise colliding numeric targets")
	}
	if owner.OwnsCaller(foreignCaller) {
		t.Fatal("foreign transport adopted original native document")
	}
	if err := host.revoke(caller.NativeTarget().ViewID, caller.Generation()); err != nil {
		t.Fatal(err)
	}
	if owner.OwnsCaller(caller) {
		t.Fatal("revoked native document remained owned")
	}
	if driver.calls != 0 {
		t.Fatal("ownership read dispatched native caller callback", driver.calls)
	}
}

func TestStatusHostOwnershipRejectsTransportOnlyViewsAndClosedHost(t *testing.T) {
	driver := &callerDriver{}
	capture := &callerCapture{}
	host := newHost(bridge.Services{Panes: capture}, driver)
	t.Cleanup(func() {
		if err := host.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	generation, err := host.transport.AttachView(77, bridge.View{Label: "w77", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.transport.Dispatch(context.Background(), bridge.NativeFrame{ViewID: 77, Generation: generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}, bridge.Request{Command: "pane_state", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if !capture.caller.Valid() {
		t.Fatal("fixture must remain valid in transport alone")
	}
	owner := requireStatusHostOwnership(t, host)
	if owner.OwnsCaller(capture.caller) {
		t.Fatal("transport-only view bypassed actual Host.views ownership")
	}
	target, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.transport.Dispatch(context.Background(), bridge.NativeFrame{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}, bridge.Request{Command: "pane_state", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	current := capture.caller
	if !owner.OwnsCaller(current) {
		t.Fatal("actual host view refused")
	}
	if err := host.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if owner.OwnsCaller(current) {
		t.Fatal("closed actual Host remained authoritative")
	}
	if driver.calls != 0 {
		t.Fatal("read invoked native callback")
	}
}

func TestStatusHostOwnershipNilHostNeverOwnsCaller(t *testing.T) {
	var host *Host
	owner := requireStatusHostOwnership(t, host)
	if owner.OwnsCaller(bridge.Caller{}) {
		t.Fatal("nil Host owned a native caller")
	}
}
