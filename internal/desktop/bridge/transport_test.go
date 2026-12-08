package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func localFixture(t *testing.T, services Services) (*Transport, NativeFrame) {
	t.Helper()
	transport := NewTransport(services)
	generation, err := transport.AttachView(1, View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	return transport, NativeFrame{ViewID: 1, Generation: generation, MainFrame: true, URL: "wails://wails/index.html#/agents", Origin: "wails://wails"}
}

func TestCallerIsolationAndStaleNativeIdentity(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	for name, mutate := range map[string]func(*NativeFrame){
		"unknown native view": func(f *NativeFrame) { f.ViewID = 2 },
		"remote document":     func(f *NativeFrame) { f.URL = "https://rooms.example/"; f.Origin = "https://rooms.example" },
		"subframe":            func(f *NativeFrame) { f.MainFrame = false },
		"origin disagreement": func(f *NativeFrame) { f.Origin = "https://rooms.example" },
		"credential URL":      func(f *NativeFrame) { f.URL = "wails://user@wails/index.html" },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := frame
			mutate(&candidate)
			_, err := transport.Dispatch(context.Background(), candidate, Request{Command: "windows_registry", Args: json.RawMessage(`{}`)})
			if !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("want unauthorized, got %v", err)
			}
		})
	}
	transport.DetachView(frame.ViewID, frame.Generation)
	if _, err := transport.AttachView(1, View{Label: "main", Origin: "wails://wails"}); err != nil {
		t.Fatal(err)
	}
	_, err := transport.Dispatch(context.Background(), frame, Request{Command: "windows_registry", Args: json.RawMessage(`{}`)})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("old native identity survived view reuse: %v", err)
	}
}

func TestUnportedCommandsNeverReturnSuccess(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	for _, command := range Commands() {
		_, err := transport.Dispatch(context.Background(), frame, Request{Command: command.Name, Args: json.RawMessage(`{}`)})
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s without service returned %v", command.Name, err)
		}
	}
	if got := len(Commands()); got != 46 {
		t.Fatalf("command inventory: %d", got)
	}
}

func TestWindowRegistryPreservesLifecycleOrderAndExcludesEphemeral(t *testing.T) {
	registry := NewWindowRegistry()
	if _, err := registry.WindowsRegistry(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("uninitialized registry: %v", err)
	}
	if err := registry.Replace([]string{"main", "w4", "w2"}); err != nil {
		t.Fatal(err)
	}
	transport, frame := localFixture(t, Services{Windows: registry})
	raw, err := transport.Dispatch(context.Background(), frame, Request{Command: "windows_registry", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `["main","w4","w2"]` {
		t.Fatalf("registry wire value: %s", raw)
	}
	if err := registry.Replace([]string{"main", "room-1"}); err == nil {
		t.Fatal("ephemeral room entered persisted window registry")
	}
	labels, _ := registry.WindowsRegistry(context.Background())
	labels[0] = "corrupt"
	unchanged, _ := registry.WindowsRegistry(context.Background())
	if !reflect.DeepEqual(unchanged, []string{"main", "w4", "w2"}) {
		t.Fatalf("registry slice escaped: %v", unchanged)
	}
}

type badgeRecorder struct{ values []uint32 }

func (b *badgeRecorder) SetBadgeCount(_ context.Context, count uint32) error {
	b.values = append(b.values, count)
	return nil
}

func TestBadgeMainSingleWriterAndUnsignedWireContract(t *testing.T) {
	badge := &badgeRecorder{}
	transport, frame := localFixture(t, Services{Badge: badge})
	for _, raw := range []string{`{"count":0}`, `{"count":4294967295}`} {
		value, err := transport.Dispatch(context.Background(), frame, Request{Command: "set_badge_count", Args: json.RawMessage(raw)})
		if err != nil || string(value) != "null" {
			t.Fatalf("badge response %s %v", value, err)
		}
	}
	generation, err := transport.AttachView(2, View{Label: "w2", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	frame.ViewID = 2
	frame.Generation = generation
	if _, err := transport.Dispatch(context.Background(), frame, Request{Command: "set_badge_count", Args: json.RawMessage(`{"count":5}`)}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(badge.values, []uint32{0, 4294967295}) {
		t.Fatalf("nonmain badge writer: %v", badge.values)
	}
	for _, raw := range []string{`{}`, `{"count":null}`, `{"count":-1}`, `{"count":4294967296}`, `{"count":1.5}`} {
		if _, err := transport.Dispatch(context.Background(), frame, Request{Command: "set_badge_count", Args: json.RawMessage(raw)}); !errors.Is(err, ErrArguments) {
			t.Errorf("accepted invalid u32 %s: %v", raw, err)
		}
	}
}

func TestCommandAndEventInventoryMatchesReadOnlySourceInventory(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "parity", "ui-desktop.json"))
	if err != nil {
		t.Fatal(err)
	}
	var inventory struct {
		Commands []struct {
			Name   string `json:"command"`
			Source string `json:"source"`
			Line   int    `json:"line"`
		} `json:"commands"`
		Events map[string]any `json:"native_events"`
	}
	if err := json.Unmarshal(raw, &inventory); err != nil {
		t.Fatal(err)
	}
	if len(Commands()) != len(inventory.Commands) {
		t.Fatalf("command count drift")
	}
	byName := map[string]Command{}
	for _, command := range Commands() {
		if _, duplicate := byName[command.Name]; duplicate {
			t.Fatalf("duplicate command %s", command.Name)
		}
		byName[command.Name] = command
	}
	for _, source := range inventory.Commands {
		command, ok := byName[source.Name]
		if !ok || command.Source != source.Source || command.Line != source.Line || command.Result == "" {
			t.Fatalf("source command drift: %#v => %#v", source, command)
		}
	}
	if len(Events()) != len(inventory.Events) {
		t.Fatalf("native event count drift")
	}
	for _, event := range Events() {
		if _, ok := inventory.Events[event.Name]; !ok {
			t.Fatalf("unknown native event %s", event.Name)
		}
	}
}

func TestReparentPreservesNativeLeaseButChangesInjectedWindowOwner(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	caller, err := transport.caller(frame)
	if err != nil {
		t.Fatal(err)
	}
	if caller.WindowLabel() != "main" {
		t.Fatal("default native parent lost")
	}
	if err := transport.ReparentView(frame.ViewID, frame.Generation, "otto-pane-window-main"); err != nil {
		t.Fatal(err)
	}
	moved, err := transport.caller(frame)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Label() != "main" || moved.WindowLabel() != "otto-pane-window-main" || !caller.Valid() {
		t.Fatal("reparent changed document identity or failed to update native window owner")
	}
	if err := transport.ReparentView(frame.ViewID, frame.Generation+1, "main"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("stale native lease reparented view: %v", err)
	}
}
