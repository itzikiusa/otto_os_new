package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

type frameworkRecorder struct {
	calls  int
	caller Caller
	args   FrameworkRuntimeArgs
	action func(Caller)
}

func (s *frameworkRecorder) InvokeFrameworkRuntime(ctx context.Context, c Caller, a FrameworkRuntimeArgs) (any, error) {
	s.calls++
	s.caller = c
	s.args = a
	if s.action != nil {
		s.action(c)
	}
	return map[string]any{"value": "actual-dispatch"}, nil
}
func frameworkRequest() Request {
	return Request{Command: "framework_runtime_call", Args: json.RawMessage(`{"object":0,"method":0,"args":{"call-id":"fixture","methodName":"main.Counter.Tick","args":[]},"webviewWindowId":99,"clientId":"untrusted","generation":99,"windowName":"w2"}`)}
}
func TestFrameworkRuntimeUsesExistingNativeCallerAdmission(t *testing.T) {
	service := &frameworkRecorder{}
	transport, frame := localFixture(t, Services{FrameworkRuntime: service})
	raw, err := transport.Dispatch(context.Background(), frame, frameworkRequest())
	if err != nil || string(raw) != `{"value":"actual-dispatch"}` || service.calls != 1 {
		t.Fatalf("trusted dispatch raw=%s err=%v calls=%d", raw, err, service.calls)
	}
	if service.caller.Label() != "main" || service.caller.WindowLabel() != "main" || !service.caller.Valid() || service.caller.Generation() != frame.Generation {
		t.Fatal("native caller replaced by client metadata")
	}
	if service.args.Object != 0 || service.args.Method != 0 || string(service.args.Args) != `{"call-id":"fixture","methodName":"main.Counter.Tick","args":[]}` {
		t.Fatalf("payload changed: %+v", service.args)
	}
	for name, mutate := range map[string]func(*NativeFrame){"subframe": func(f *NativeFrame) { f.MainFrame = false }, "foreign-origin": func(f *NativeFrame) { f.URL = "http://127.0.0.1:8991/"; f.Origin = "http://127.0.0.1:8991" }, "stale-generation": func(f *NativeFrame) { f.Generation++ }, "unknown-view": func(f *NativeFrame) { f.ViewID++ }} {
		t.Run(name, func(t *testing.T) {
			candidate := frame
			mutate(&candidate)
			before := service.calls
			if _, err := transport.Dispatch(context.Background(), candidate, frameworkRequest()); !errors.Is(err, ErrUnauthorized) || service.calls != before {
				t.Fatalf("unauthorized frame reached framework: %v", err)
			}
		})
	}
	transport.DetachView(frame.ViewID, frame.Generation)
	if _, err := transport.Dispatch(context.Background(), frame, frameworkRequest()); !errors.Is(err, ErrUnauthorized) || service.calls != 1 {
		t.Fatal("retired native document reached framework")
	}
}
func TestFrameworkRuntimePreservesOriginalSecondaryRoleBoundary(t *testing.T) {
	service := &frameworkRecorder{}
	transport := NewTransport(Services{FrameworkRuntime: service})
	tested := 0
	for index, label := range []string{"w2", "host-room-1", "otto-tray", "otto-assistant"} {
		generation, err := transport.AttachView(uint64(index+1), View{Label: label, Origin: "wails://wails"})
		if err != nil {
			continue
		}
		tested++
		frame := NativeFrame{ViewID: uint64(index + 1), Generation: generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
		if _, err := transport.Dispatch(context.Background(), frame, frameworkRequest()); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("%s gained framework main-window authority: %v", label, err)
		}
	}
	if service.calls != 0 || tested == 0 {
		t.Fatal("secondary authority boundary was not exercised")
	}
}
func TestFrameworkRuntimeNilMalformedCanceledAndRevokedRemainFailures(t *testing.T) {
	transport, frame := localFixture(t, Services{})
	if _, err := transport.Dispatch(context.Background(), frame, frameworkRequest()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("absent adapter became success: %v", err)
	}
	service := &frameworkRecorder{}
	transport, frame = localFixture(t, Services{FrameworkRuntime: service})
	for _, raw := range []string{`{}`, `{"Object":0,"method":0}`, `{"object":0}`, `{"object":"zero","method":0}`, `{"object":0,"method":null}`} {
		before := service.calls
		if _, err := transport.Dispatch(context.Background(), frame, Request{Command: "framework_runtime_call", Args: json.RawMessage(raw)}); !errors.Is(err, ErrArguments) || before != service.calls {
			t.Fatalf("malformed %s reached adapter: %v", raw, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := transport.Dispatch(ctx, frame, frameworkRequest()); !errors.Is(err, context.Canceled) || service.calls != 0 {
		t.Fatal("canceled framework dispatch entered adapter")
	}
	service.action = func(c Caller) { transport.DetachView(frame.ViewID, frame.Generation) }
	if _, err := transport.Dispatch(context.Background(), frame, frameworkRequest()); !errors.Is(err, ErrUnauthorized) || service.calls != 1 {
		t.Fatal("retired document got successful framework response")
	}
}
func TestFrameworkRuntimeDoesNotAlterSourceSDKCommandInventory(t *testing.T) {
	names := func(rows []Command) []string {
		out := []string{}
		for _, r := range rows {
			out = append(out, r.Name)
		}
		return out
	}
	custom := []string{"pane_open", "pane_layout", "pane_state", "pane_to_host", "pane_to_guest", "pane_detach", "pane_return", "pane_window_action", "pane_monitors", "pane_close", "pane_focus", "daemon_status", "daemon_start", "daemon_restart", "daemon_install", "set_badge_count", "browser_open", "browser_bounds", "browser_navigate", "browser_eval", "browser_reload", "browser_show", "browser_hide", "browser_hide_all", "browser_close", "browser_close_all", "browser_devtools", "windows_registry", "snip_get_shortcut", "snip_set_shortcut", "open_snip_window", "shortcuts_list", "shortcuts_set", "shortcuts_reset", "bar_show", "bar_hide", "bar_toggle", "bar_resize", "tray_set_status", "tray_popover_hide", "tray_info", "open_popout", "open_in_otto", "open_room_window", "open_host_room_window", "get_host_room_context"}
	builtins := []string{"window_background_state", "continuity_status", "continuity_begin", "continuity_assert", "continuity_data_ready", "continuity_commit", "continuity_abort", "window_close", "window_start_dragging", "window_toggle_maximize", "window_set_focus", "webview_set_zoom", "window_close_guard", "window_close_decide", "plugin:opener|open_url", "plugin:shell|open", "plugin:notification|is_permission_granted", "plugin:notification|request_permission", "plugin:notification|notify"}
	builtins = append(builtins, "browser_surface_begin", "browser_surface_transition", "browser_surface_command", "browser_clear_data")
	if !reflect.DeepEqual(names(Commands()), custom) || !reflect.DeepEqual(names(BuiltinCommands()), builtins) {
		t.Fatal("framework adapter changed source SDK catalog")
	}
	for _, name := range append(names(Commands()), names(BuiltinCommands())...) {
		if name == "framework_runtime_call" {
			t.Fatal("internal adapter entered user command catalog")
		}
	}
}

func TestBrowserPresentationBeginAdditiveMetadataPreservesRequiredArguments(t *testing.T) {
	count := 0
	for _, command := range BuiltinCommands() {
		if command.Name == "browser_surface_begin" {
			count++
			if !reflect.DeepEqual(command.required, []string{"requestId"}) || command.Result != "BrowserSurfaceBeginReceipt" {
				t.Fatalf("begin metadata omits its strict request/receipt: %#v", command)
			}
		}
	}
	if count != 1 {
		t.Fatalf("begin must be one additive builtin, got %d", count)
	}
}
