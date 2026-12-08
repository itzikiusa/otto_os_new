package sessionhttp

import (
	ws "github.com/gorilla/websocket"
	"net/http"
	"otto/internal/rooms/session"
	"strings"
	"testing"
)

func TestMembershipSocketUpgradeUsesOnlyExactRoomCapability(t *testing.T) {
	f := setup(t)
	host, e := f.service.Registry().Create("private-session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	origin := "ws" + strings.TrimPrefix(f.server.URL, "http")
	for _, c := range []struct {
		path      string
		protocols []string
		want      int
	}{{"/ws/rooms/" + host.RoomID, []string{"otto-room", f.token}, 401}, {"/ws/rooms/" + host.RoomID + "?token=x", []string{"otto-room", host.Token}, 401}, {"/ws/rooms/" + host.RoomID + "?", []string{"otto-room", host.Token}, 401}, {"/ws/rooms/" + host.RoomID, []string{"otto-room", host.Token, "third"}, 401}, {"/ws/rooms/%FF", []string{"otto-room", host.Token}, 400}} {
		dialer := ws.Dialer{Subprotocols: c.protocols}
		conn, res, e := dialer.Dial(origin+c.path, http.Header{"Authorization": []string{"Bearer " + f.token}})
		if conn != nil {
			conn.Close()
		}
		if e == nil || res == nil || res.StatusCode != c.want {
			t.Fatalf("capability refusal status want%d", c.want)
		}
		res.Body.Close()
	}
}
func TestTerminalSocketRefusesPendingBeforeCapturedProcess(t *testing.T) {
	f := setup(t)
	host, e := f.service.Registry().Create("session", f.owner, "Host", "Session", "shell")
	if e != nil {
		t.Fatal(e)
	}
	invite, e := f.service.Registry().Invite(host.RoomID, f.owner, session.Viewer)
	if e != nil {
		t.Fatal(e)
	}
	guest, e := f.service.Registry().Join(host.RoomID, invite, "Guest")
	if e != nil {
		t.Fatal(e)
	}
	dialer := ws.Dialer{Subprotocols: []string{"otto-room", guest.Token}}
	conn, res, e := dialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws/rooms/"+host.RoomID+"/terminal", nil)
	if conn != nil {
		conn.Close()
	}
	if e == nil || res == nil || res.StatusCode != 403 {
		t.Fatal("pending terminal capability not refused before process lookup")
	}
	res.Body.Close()
}
