package rooms

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"otto/internal/desktop/bridge"
	"otto/internal/desktop/windows"
)

type nativeRecorder struct {
	live     []windows.Window
	created  []windows.ViewSpec
	focused  []string
	urls     map[string]string
	failure  error
	onCreate func(windows.ViewSpec)
}

func (n *nativeRecorder) WithCaller(ctx context.Context, c bridge.Caller, fn func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !c.Valid() {
		return bridge.ErrUnauthorized
	}
	return fn(n.urls[c.Label()])
}
func (n *nativeRecorder) Windows(context.Context) ([]windows.Window, error) {
	return append([]windows.Window(nil), n.live...), nil
}
func (n *nativeRecorder) Focus(_ context.Context, label string) error {
	n.focused = append(n.focused, label)
	return nil
}
func (n *nativeRecorder) CreateView(_ context.Context, spec windows.ViewSpec) error {
	n.created = append(n.created, spec)
	if n.failure != nil {
		return n.failure
	}
	n.live = append(n.live, windows.Window{Frame: windows.Frame{Label: spec.Label}})
	n.urls[spec.Label] = spec.URL
	if n.onCreate != nil {
		n.onCreate(spec)
	}
	return nil
}
func fixture(t *testing.T) (*Service, *nativeRecorder, *bridge.Transport, bridge.NativeFrame) {
	t.Helper()
	native := &nativeRecorder{urls: map[string]string{"main": "wails://wails/index.html"}}
	service := New(native)
	transport := bridge.NewTransport(bridge.Services{Rooms: service})
	generation, err := transport.AttachView(1, bridge.View{Label: "main", Origin: "wails://wails"})
	if err != nil {
		t.Fatal(err)
	}
	return service, native, transport, bridge.NativeFrame{ViewID: 1, Generation: generation, MainFrame: true, URL: "wails://wails/index.html", Origin: "wails://wails"}
}
func dispatch(t *testing.T, transport *bridge.Transport, frame bridge.NativeFrame, command string, args any) (json.RawMessage, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return transport.Dispatch(context.Background(), frame, bridge.Request{Command: command, Args: raw})
}
func TestInvitationProviderCreatesFreshRoleAndMasksNativeBuildErrors(t *testing.T) {
	_, native, transport, frame := fixture(t)
	raw, err := dispatch(t, transport, frame, "open_room_window", bridge.RoomArgs{URL: invite})
	if err != nil || string(raw) != `"room-1"` {
		t.Fatalf("invite open %s %v", raw, err)
	}
	spec := native.created[0]
	if spec.Role != windows.RoleInvitation || spec.URL != invite || spec.Title != "Otto room — https://rooms.example" {
		t.Fatalf("wrong native invitation spec %+v", spec)
	}
	native.failure = errors.New("framework contains secret-bearing invitation URL")
	_, err = dispatch(t, transport, frame, "open_room_window", bridge.RoomArgs{URL: invite})
	if err == nil || err.Error() != "Otto could not open the room window" {
		t.Fatalf("native URL error leak %v", err)
	}
	native.failure = nil
	raw, err = dispatch(t, transport, frame, "open_room_window", bridge.RoomArgs{URL: invite})
	if err != nil || string(raw) != `"room-3"` {
		t.Fatal("failed native label reused")
	}
}
func TestHostedContextExistsBeforeNativeNavigationAndNeverEntersScriptsOrURL(t *testing.T) {
	_, native, transport, frame := fixture(t)
	args := bridge.HostRoomArgs{Origin: "https://rooms.example/", Credential: credential()}
	var hosted bridge.NativeFrame
	native.onCreate = func(spec windows.ViewSpec) {
		if spec.Role != windows.RoleHostedRoom {
			return
		}
		generation, err := transport.AttachView(2, bridge.View{Label: spec.Label, Origin: "wails://wails"})
		if err != nil {
			t.Fatal(err)
		}
		hosted = bridge.NativeFrame{ViewID: 2, Generation: generation, MainFrame: true, URL: spec.URL, Origin: "wails://wails"}
		raw, err := dispatch(t, transport, hosted, "get_host_room_context", bridge.NoArgs{})
		if err != nil {
			t.Fatalf("pre-navigation context missing %v", err)
		}
		var got bridge.HostRoomContext
		if json.Unmarshal(raw, &got) != nil || got.Origin != "https://rooms.example" || got.Credential != credential() {
			t.Fatal("wrong native-only context")
		}
	}
	raw, err := dispatch(t, transport, frame, "open_host_room_window", args)
	if err != nil || string(raw) != `"host-room-1"` {
		t.Fatalf("host open %s %v", raw, err)
	}
	spec := native.created[0]
	encoded, _ := json.Marshal(spec)
	if strings.Contains(string(encoded), credential().Token) || strings.Contains(string(encoded), credential().MemberID) || spec.URL != "wails://wails/index.html#/room-host/room_123" {
		t.Fatal("credentials escaped native context map")
	}
	native.urls["host-room-1"] = "wails://wails/index.html#/room-host/other"
	if _, err = dispatch(t, transport, hosted, "get_host_room_context", bridge.NoArgs{}); err == nil || err.Error() != "Hosted room context is unavailable" {
		t.Fatalf("stale captured URL leaked context %v", err)
	}
}
func TestDuplicateHostedOpenFocusesExistingAndKeepsOriginalCredential(t *testing.T) {
	service, native, transport, frame := fixture(t)
	args := bridge.HostRoomArgs{Origin: "https://rooms.example", Credential: credential()}
	if _, err := dispatch(t, transport, frame, "open_host_room_window", args); err != nil {
		t.Fatal(err)
	}
	replacement := args
	replacement.Credential.Token = "replacement0123456789abcdef"
	raw, err := dispatch(t, transport, frame, "open_host_room_window", replacement)
	if err != nil || string(raw) != `"host-room-1"` || len(native.created) != 1 {
		t.Fatal("live hosted room overwritten or duplicated")
	}
	if len(native.focused) != 2 || service.open["host-room-1"].Credential.Token != credential().Token {
		t.Fatal("stale credential replaced native context")
	}
	service.Destroyed("host-room-1")
	native.live = nil
	if len(service.open) != 0 {
		t.Fatal("actual destruction did not remove context")
	}
	raw, err = dispatch(t, transport, frame, "open_host_room_window", replacement)
	if err != nil || string(raw) != `"host-room-2"` {
		t.Fatalf("destroyed hosted label reused %s %v", raw, err)
	}
}
func TestHostedFailureRollsBackNativeCredentialAndStaleCallerHasNoEffect(t *testing.T) {
	service, native, transport, frame := fixture(t)
	native.failure = errors.New("secret native failure")
	_, err := dispatch(t, transport, frame, "open_host_room_window", bridge.HostRoomArgs{Origin: "https://rooms.example", Credential: credential()})
	if err == nil || err.Error() != "Otto could not open the hosted room window" || len(service.open) != 0 {
		t.Fatal("native failure leaked or left credential map")
	}
	transport.DetachView(frame.ViewID, frame.Generation)
	before := len(native.created)
	if _, err := dispatch(t, transport, frame, "open_room_window", bridge.RoomArgs{URL: invite}); !errors.Is(err, bridge.ErrUnauthorized) || len(native.created) != before {
		t.Fatal("stale native caller created invitation")
	}
}

func TestHostedConcurrentOpenWaitsForActualCreationAndKeepsOriginalCredential(t *testing.T) {
	service, native, transport, frame := fixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	native.onCreate = func(windows.ViewSpec) { close(entered); <-release }
	type result struct {
		raw json.RawMessage
		err error
	}
	first, second := make(chan result, 1), make(chan result, 1)
	args := bridge.HostRoomArgs{Origin: "https://rooms.example", Credential: credential()}
	encoded, _ := json.Marshal(args)
	go func() {
		raw, err := transport.Dispatch(context.Background(), frame, bridge.Request{Command: "open_host_room_window", Args: encoded})
		first <- result{raw, err}
	}()
	<-entered
	args.Credential.Token = "replacement0123456789abcdef"
	replacement, _ := json.Marshal(args)
	go func() {
		raw, err := transport.Dispatch(context.Background(), frame, bridge.Request{Command: "open_host_room_window", Args: replacement})
		second <- result{raw, err}
	}()
	select {
	case <-second:
		t.Fatal("concurrent open returned before actual native creation finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	for _, ch := range []chan result{first, second} {
		got := <-ch
		if got.err != nil || string(got.raw) != `"host-room-1"` {
			t.Fatalf("serialized open %s %v", got.raw, got.err)
		}
	}
	if len(native.created) != 1 || service.open["host-room-1"].Credential != credential() {
		t.Fatal("concurrent stale credential replaced live context")
	}
}
