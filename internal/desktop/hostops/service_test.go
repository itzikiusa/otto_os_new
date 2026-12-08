package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"otto/internal/desktop/bridge"
)

type fakeBackend struct {
	actions       []WindowAction
	zooms         []float64
	opens         []string
	notifications []bridge.NotificationOptions
	guards        map[bridge.EventTarget]func() bool
	closed        int
	failure       error
	onInstall     func(func() bool)
}

func (b *fakeBackend) Window(_ context.Context, c bridge.Caller, a WindowAction) error {
	b.actions = append(b.actions, a)
	if b.failure != nil {
		return b.failure
	}
	if a == Close {
		if callback := b.guards[c.NativeTarget()]; callback != nil && callback() {
			return nil
		}
		b.closed++
	}
	if a == Destroy {
		b.closed++
	}
	return nil
}
func (b *fakeBackend) Zoom(_ context.Context, _ bridge.Caller, scale float64) error {
	b.zooms = append(b.zooms, scale)
	return b.failure
}
func (b *fakeBackend) SetCloseGuard(_ context.Context, c bridge.Caller, enabled bool, callback func() bool) error {
	if enabled && b.onInstall != nil {
		b.onInstall(callback)
	}
	if b.failure != nil {
		return b.failure
	}
	if b.guards == nil {
		b.guards = map[bridge.EventTarget]func() bool{}
	}
	if enabled {
		b.guards[c.NativeTarget()] = callback
	} else {
		delete(b.guards, c.NativeTarget())
	}
	return nil
}
func (b *fakeBackend) Open(_ context.Context, _ bridge.Caller, target string, _ *string) error {
	b.opens = append(b.opens, target)
	return b.failure
}
func (b *fakeBackend) Notify(_ context.Context, _ bridge.Caller, n bridge.NotificationOptions) error {
	b.notifications = append(b.notifications, n)
	return b.failure
}

type eventRecord struct {
	target bridge.EventTarget
	name   string
	raw    json.RawMessage
}
type eventSink struct {
	records []eventRecord
	failure error
}

func (s *eventSink) Deliver(_ context.Context, target bridge.EventTarget, name string, raw json.RawMessage) error {
	s.records = append(s.records, eventRecord{target, name, raw})
	return s.failure
}
func fixture(t *testing.T) (*Service, *fakeBackend, *eventSink, *bridge.Transport, bridge.NativeFrame) {
	t.Helper()
	backend := &fakeBackend{}
	events := &eventSink{}
	service := New(backend, events, nil)
	transport := bridge.NewTransport(bridge.Services{Builtins: service})
	generation, err := transport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	return service, backend, events, transport, bridge.NativeFrame{ViewID: 1, Generation: generation, MainFrame: true, Origin: "wails://wails", URL: "wails://wails/index.html#/agents"}
}
func invoke(t *testing.T, tr *bridge.Transport, f bridge.NativeFrame, name, args string) json.RawMessage {
	t.Helper()
	raw, err := tr.Dispatch(context.Background(), f, bridge.Request{Command: name, Args: json.RawMessage(args)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestBuiltinCatalogDoesNotRewriteOriginalCommands(t *testing.T) {
	if len(bridge.Commands()) != 46 || len(bridge.Events()) != 11 {
		t.Fatal("source custom inventory changed")
	}
	seen := map[string]bool{}
	for _, c := range bridge.BuiltinCommands() {
		if seen[c.Name] {
			t.Fatal("duplicate builtin")
		}
		seen[c.Name] = true
	}
	for _, name := range []string{"window_close", "window_start_dragging", "window_toggle_maximize", "window_set_focus", "webview_set_zoom", "window_close_guard", "window_close_decide", "plugin:opener|open_url", "plugin:shell|open", "plugin:notification|is_permission_granted", "plugin:notification|request_permission", "plugin:notification|notify"} {
		if !seen[name] {
			t.Errorf("missing %s", name)
		}
	}
}
func TestWindowAndZoomUseActualCallerWithoutPageIDs(t *testing.T) {
	_, backend, _, tr, f := fixture(t)
	for _, name := range []string{"window_start_dragging", "window_toggle_maximize", "window_close"} {
		if got := invoke(t, tr, f, name, `{"windowId":"other","label":"w999"}`); string(got) != "null" {
			t.Fatal(string(got))
		}
	}
	if !reflect.DeepEqual(backend.actions, []WindowAction{StartDragging, ToggleMaximize, Close}) {
		t.Fatal(backend.actions)
	}
	for _, scale := range []string{"1.25", "0", "-1"} {
		invoke(t, tr, f, "webview_set_zoom", `{"scale":`+scale+`}`)
	}
	if !reflect.DeepEqual(backend.zooms, []float64{1.25, 0, -1}) {
		t.Fatal("invented zoom clamp", backend.zooms)
	}
	bad := f
	bad.MainFrame = false
	if _, err := tr.Dispatch(context.Background(), bad, bridge.Request{Command: "window_close", Args: json.RawMessage(`{}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("subframe %v", err)
	}
}
func TestSourceUnavailableFocusAndOpenerScopeAreNotBroadened(t *testing.T) {
	_, backend, _, tr, f := fixture(t)
	for _, request := range []bridge.Request{{Command: "window_set_focus", Args: json.RawMessage(`{}`)}, {Command: "plugin:opener|open_url", Args: json.RawMessage(`{"url":"https://example.com"}`)}} {
		if _, err := tr.Dispatch(context.Background(), f, request); !errors.Is(err, bridge.ErrUnauthorized) {
			t.Errorf("source denied capability %s: %v", request.Command, err)
		}
	}
	if len(backend.actions) != 0 || len(backend.opens) != 0 {
		t.Fatal("denied IPC reached OS")
	}
}
func TestShellOpenMatchesSourceRegexAndDoesNotInventWorkspaceFence(t *testing.T) {
	_, backend, _, tr, f := fixture(t)
	for _, target := range []string{"https://example.com/path", "http://127.0.0.1:7700/", "mailto:someone@example.com", "tel:1234", "https://éxample.com/"} {
		invoke(t, tr, f, "plugin:shell|open", `{"path":`+quote(target)+`}`)
	}
	for _, target := range []string{"/Users/person/outside-workspace/file.txt", "file:///tmp/file", "javascript:alert(1)", "HTTP://example.com", "http://x", "tel:a"} {
		if _, err := tr.Dispatch(context.Background(), f, bridge.Request{Command: "plugin:shell|open", Args: json.RawMessage(`{"path":` + quote(target) + `}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
			t.Errorf("scope accepted %q: %v", target, err)
		}
	}
	if len(backend.opens) != 5 {
		t.Fatal(backend.opens)
	}
}
func quote(s string) string { b, _ := json.Marshal(s); return string(b) }
func TestNotificationDesktopPermissionAndAttemptSemantics(t *testing.T) {
	_, backend, _, tr, f := fixture(t)
	if got := invoke(t, tr, f, "plugin:notification|is_permission_granted", `{}`); string(got) != "true" {
		t.Fatal(string(got))
	}
	if got := invoke(t, tr, f, "plugin:notification|request_permission", `{}`); string(got) != `"granted"` {
		t.Fatal(string(got))
	}
	backend.failure = errors.New("OS denied asynchronous delivery")
	if got := invoke(t, tr, f, "plugin:notification|notify", `{"options":{"title":"Build done","body":"Finished","ignoredMobileOption":true}}`); string(got) != "null" {
		t.Fatal(string(got))
	}
	if len(backend.notifications) != 1 || backend.notifications[0].Title == nil || *backend.notifications[0].Title != "Build done" {
		t.Fatal("actual notification not attempted")
	}
}
func TestCloseRequestCanPreventThenApproveOnlyBoundCaller(t *testing.T) {
	_, backend, events, tr, f := fixture(t)
	invoke(t, tr, f, "window_close_guard", `{"enabled":true}`)
	invoke(t, tr, f, "window_close", `{}`)
	if backend.closed != 0 || len(events.records) != 1 {
		t.Fatal("close did not defer")
	}
	var first struct {
		RequestID string `json:"requestId"`
	}
	if err := json.Unmarshal(events.records[0].raw, &first); err != nil || first.RequestID == "" {
		t.Fatal("no native close token")
	}
	if events.records[0].target != (bridge.EventTarget{ViewID: 1, Generation: f.Generation}) || events.records[0].name != "otto://window-close-requested" {
		t.Fatal("event was not caller scoped")
	}
	invoke(t, tr, f, "window_close_decide", `{"requestId":`+quote(first.RequestID)+`,"allow":false}`)
	if backend.closed != 0 {
		t.Fatal("preventDefault closed window")
	}
	invoke(t, tr, f, "window_close", `{}`)
	var next struct {
		RequestID string `json:"requestId"`
	}
	json.Unmarshal(events.records[1].raw, &next)
	generation, err := tr.AttachView(2, bridge.View{Label: "w2", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	foreign := f
	foreign.ViewID = 2
	foreign.Generation = generation
	if _, err := tr.Dispatch(context.Background(), foreign, bridge.Request{Command: "window_close_decide", Args: json.RawMessage(`{"requestId":` + quote(next.RequestID) + `,"allow":true}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatalf("foreign close approval: %v", err)
	}
	invoke(t, tr, f, "window_close_decide", `{"requestId":`+quote(next.RequestID)+`,"allow":true}`)
	if backend.closed != 1 {
		t.Fatal("approved close not executed")
	}
	if _, err := tr.Dispatch(context.Background(), f, bridge.Request{Command: "window_close_decide", Args: json.RawMessage(`{"requestId":` + quote(next.RequestID) + `,"allow":true}`)}); !errors.Is(err, bridge.ErrUnauthorized) {
		t.Fatal("replayed close token")
	}
}
func TestStaleGuardAndUnlistenNeverCloseNewDocument(t *testing.T) {
	_, backend, events, tr, f := fixture(t)
	invoke(t, tr, f, "window_close_guard", `{"enabled":true}`)
	old := backend.guards[bridge.EventTarget{ViewID: 1, Generation: f.Generation}]
	tr.DetachView(1, f.Generation)
	generation, err := tr.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	if old() {
		t.Fatal("stale document kept native close blocked")
	}
	if len(events.records) != 0 {
		t.Fatal("stale event delivered")
	}
	f.Generation = generation
	invoke(t, tr, f, "window_close_guard", `{"enabled":true}`)
	invoke(t, tr, f, "window_close_guard", `{"enabled":false}`)
	invoke(t, tr, f, "window_close", `{}`)
	if backend.closed != 1 {
		t.Fatal("unlisten left guard installed")
	}
}
func TestMissingBuiltinsAndNativeFailuresAreHonest(t *testing.T) {
	_, backend, _, tr, f := fixture(t)
	wanted := errors.New("actual window is gone")
	backend.failure = wanted
	if _, err := tr.Dispatch(context.Background(), f, bridge.Request{Command: "window_close", Args: json.RawMessage(`{}`)}); !errors.Is(err, wanted) {
		t.Fatal(err)
	}
	empty := bridge.NewTransport(bridge.Services{})
	g, _ := empty.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	f.Generation = g
	surfaceArgs := map[string]string{
		"browser_surface_begin":      `{"requestId":"req-1"}`,
		"browser_surface_transition": `{"requestId":"life-1:r:1","lifetime":"life-1","revision":"1","desired":"parked"}`,
		"browser_surface_command":    `{"requestId":"life-1:e:ep-1:s:1","lifetime":"life-1","epoch":"ep-1","sequence":"1","operation":"show","id":"tab-1"}`,
	}
	for _, command := range bridge.BuiltinCommands() {
		rawArgs := `{}`
		if custom, ok := surfaceArgs[command.Name]; ok {
			rawArgs = custom
		}
		_, err := empty.Dispatch(context.Background(), f, bridge.Request{Command: command.Name, Args: json.RawMessage(rawArgs)})
		if !errors.Is(err, bridge.ErrUnavailable) {
			t.Errorf("missingservice %s: %v", command.Name, err)
		}
	}
}

func TestCloseGuardInterceptsAsSoonAsNativeDelegateIsInstalled(t *testing.T) {
	_, backend, events, tr, f := fixture(t)
	backend.onInstall = func(callback func() bool) {
		if !callback() {
			t.Error("close during installation was not deferred")
		}
	}
	invoke(t, tr, f, "window_close_guard", `{"enabled":true}`)
	if len(events.records) != 1 {
		t.Fatal("close during native installation was lost")
	}
}
