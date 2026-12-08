package rooms

import (
	"otto/internal/desktop/bridge"
	"strings"
	"testing"
)

const invite = "https://rooms.example/#/room/room_123/0123456789abcdef0123456789abcdef"

func TestSourceInvitationOriginsAndNavigation(t *testing.T) {
	for _, origin := range []string{"https://rooms.example", "https://host.example:8443", "http://127.0.0.1:7700", "http://[::1]:7700", "http://localhost:7700", "http://127.1:7700"} {
		context, err := parseInvitation(origin + "/#/room/room_123/0123456789abcdef0123456789abcdef")
		if err != nil || context.RoomID != "room_123" {
			t.Fatalf("source invitation %q: %+v %v", origin, context, err)
		}
	}
	context, err := parseInvitation(invite)
	if err != nil {
		t.Fatal(err)
	}
	for _, destination := range []string{invite, "https://rooms.example/#/room/room_123"} {
		if !allowsInvitation(context, destination) {
			t.Errorf("source allowed navigation rejected %q", destination)
		}
	}
	for _, destination := range []string{"https://other.example/#/room/room_123", "https://rooms.example:8443/#/room/room_123", "http://rooms.example/#/room/room_123", "https://rooms.example/#/room/other", "https://rooms.example/#/room/room_123/replacement_invite", "https://rooms.example/#/settings", "https://rooms.example/", "https://rooms.example/api/v1/sessions#/room/room_123", "https://rooms.example/?token=secret#/room/room_123", "https://user@rooms.example/#/room/room_123", "wails://wails/#/room/room_123"} {
		if allowsInvitation(context, destination) {
			t.Errorf("source forbidden navigation accepted %q", destination)
		}
	}
}
func TestSourceInvitationErrorsNeverEchoSecrets(t *testing.T) {
	for _, raw := range []string{"http://rooms.example/#/room/id/0123456789abcdef", "http://localhost./#/room/id/0123456789abcdef", "http://[::ffff:127.0.0.1]/#/room/id/0123456789abcdef", "wails://wails/#/room/id/0123456789abcdef", "https://tauri.localhost/#/room/id/0123456789abcdef", "https://tauri.localhost:8443/#/room/id/0123456789abcdef", "https://user:password@rooms.example/#/room/id/0123456789abcdef", "https://rooms.example/?token=secret#/room/id/0123456789abcdef", "https://rooms.example/api/v1/#/room/id/0123456789abcdef", "https://rooms.example/#/agents/id", "https://rooms.example/#/room/id", "https://rooms.example/#/room/id/invite/extra", "https://rooms.example/#/room/id/%2Fsecret", "https://rooms.example/#/room/id/has space", "https://rooms.example/#/room/../0123456789abcdef", "https://rooms.example/#/room/id/short", strings.Repeat("a", 2049)} {
		_, err := parseInvitation(raw)
		if err == nil || err.Error() != "Use an HTTPS Otto invitation with a room ID and invitation code" || strings.Contains(err.Error(), raw) {
			t.Fatalf("invalid invitation leaked/accepted %q: %v", raw, err)
		}
	}
}
func credential() bridge.RoomCredential {
	return bridge.RoomCredential{RoomID: "room_123", MemberID: "member-456", Token: "0123456789abcdef0123456789abcdef"}
}
func TestSourceHostedContextCanonicalOriginAndOpaqueFields(t *testing.T) {
	for _, origin := range []string{"https://rooms.example", "https://rooms.example:8443", "http://127.0.0.1:7700", "http://localhost:7700", "http://[::1]:7700"} {
		context, err := parseContext(origin+"/", credential())
		if err != nil || context.Origin != origin || context.Credential != credential() {
			t.Fatalf("source host context %q: %+v %v", origin, context, err)
		}
	}
	context, err := parseContext("https://ROOMS.EXAMPLE:443/", credential())
	if err != nil || context.Origin != "https://rooms.example" {
		t.Fatalf("canonical host origin %+v %v", context, err)
	}
	for _, origin := range []string{"http://rooms.example", "https://tauri.localhost", "https://user:secret@rooms.example", "https://rooms.example/?", "https://rooms.example/#", "https://rooms.example/path", " https://rooms.example"} {
		if _, err := parseContext(origin, credential()); err == nil || err.Error() != "Hosted room context is invalid" {
			t.Fatalf("source invalid context %q %v", origin, err)
		}
	}
	for _, bad := range []bridge.RoomCredential{{RoomID: "", MemberID: "member", Token: credential().Token}, {RoomID: "room", MemberID: "a/b", Token: credential().Token}, {RoomID: "room", MemberID: "member", Token: "short"}, {RoomID: strings.Repeat("a", 129), MemberID: "member", Token: credential().Token}, {RoomID: "room", MemberID: "member", Token: strings.Repeat("a", 513)}} {
		if _, err := parseContext("https://rooms.example", bad); err == nil {
			t.Fatal("invalid opaque credential accepted")
		}
	}
}
func TestSourceRoomCallerRolesAndExactHostedRoute(t *testing.T) {
	for _, label := range []string{"main", "w23", "otto-pane-main", "otto-pane-w23", "popout-1"} {
		if !trustedHostedCaller(label, "wails://wails/index.html") {
			t.Errorf("source local host caller rejected %s", label)
		}
	}
	for _, label := range []string{"room-1", "host-room-1", "otto-tray", "otto-bar", "otto-pane-popout-1", "w"} {
		if trustedHostedCaller(label, "wails://wails/index.html") {
			t.Errorf("source host caller escalation %s", label)
		}
	}
	if !trustedInvitationCaller("main", "wails://wails/") || trustedInvitationCaller("room-1", "wails://wails/") || trustedInvitationCaller("main", "https://rooms.example/") {
		t.Fatal("invitation caller origin/role boundary")
	}
	if !allowsHosted("room_123", "wails://wails/index.html#/room-host/room_123") {
		t.Fatal("own hosted route rejected")
	}
	for _, raw := range []string{"wails://wails/index.html#/room-host/other", "wails://wails/index.html?x=1#/room-host/room_123", "wails://wails/index.html?#/room-host/room_123", "wails://wails/#/room-host/room_123", "https://rooms.example/#/room-host/room_123"} {
		if allowsHosted("room_123", raw) {
			t.Errorf("host route boundary accepted %s", raw)
		}
	}
}
