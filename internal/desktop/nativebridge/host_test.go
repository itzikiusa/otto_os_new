package nativebridge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"otto/internal/desktop/bridge"
)

func TestNativeIdentityCannotBeSelectedByRequestJSON(t *testing.T) {
	registry := bridge.NewWindowRegistry()
	if err := registry.Replace([]string{"main", "w2"}); err != nil {
		t.Fatal(err)
	}
	host := newHost(bridge.Services{Windows: registry}, nil)
	frame, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	native := NativeMessage{ViewID: 1, Generation: frame.Generation, MainFrame: true, URL: "wails://wails/index.html#/agents", Origin: "wails://wails"}
	raw := json.RawMessage(`{"id":"1","command":"windows_registry","args":{},"caller":"room-1","origin":"https://evil.example","generation":99}`)
	response := host.request(context.Background(), native, raw)
	if response.Error != nil || string(response.Result) != `["main","w2"]` {
		t.Fatalf("page metadata changed native identity: %#v", response)
	}
	for _, candidate := range []NativeMessage{
		{ViewID: 1, Generation: frame.Generation, MainFrame: false, URL: native.URL, Origin: native.Origin},
		{ViewID: 1, Generation: frame.Generation, MainFrame: true, URL: "https://remote.example/", Origin: "https://remote.example"},
		{ViewID: 1, Generation: frame.Generation + 1, MainFrame: true, URL: native.URL, Origin: native.Origin},
	} {
		result := host.request(context.Background(), candidate, raw)
		if result.Error == nil || *result.Error != bridge.ErrUnauthorized.Error() {
			t.Fatalf("unauthorized native frame accepted: %#v", result)
		}
	}
}
func TestAdapterUnknownAndUnimplementedCommandsRejectWithoutSuccessEnvelope(t *testing.T) {
	host := newHost(bridge.Services{}, nil)
	target, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	frame := NativeMessage{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
	for command, wanted := range map[string]error{"daemon_status": bridge.ErrUnavailable, "does-not-exist": bridge.ErrUnknownCommand} {
		raw, _ := json.Marshal(map[string]any{"id": "req", "command": command, "args": map[string]any{}})
		result := host.request(context.Background(), frame, raw)
		if result.Error == nil || *result.Error != wanted.Error() || result.Result != nil {
			t.Fatalf("missing command returned success: %#v", result)
		}
	}
}
func TestDocumentReplacementRevokesPendingCallerAndCloseIsIdempotent(t *testing.T) {
	host := newHost(bridge.Services{}, nil)
	target, err := host.register(1, "main", "wails://wails")
	if err != nil {
		t.Fatal(err)
	}
	frame := NativeMessage{ViewID: 1, Generation: target.Generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
	replacement, err := host.documentReady(frame)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Generation == target.Generation {
		t.Fatal("new document retained old lease")
	}
	if host.authorized(frame) {
		t.Fatal("old document still authorized")
	}
	if err := host.revoke(1, replacement.Generation); err != nil {
		t.Fatal(err)
	}
	if err := host.revoke(1, replacement.Generation); err != nil && !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal(err)
	}
	if host.authorized(NativeMessage{ViewID: 1, Generation: replacement.Generation, MainFrame: true, URL: frame.URL, Origin: frame.Origin}) {
		t.Fatal("closed view still authorized")
	}
}
