package sessionhttp

import (
	"context"
	"encoding/json"
	ws "github.com/gorilla/websocket"
	"os"
	"otto/internal/pty"
	"otto/internal/rooms/session"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func rootSocket(t *testing.T, f fixture, id, token string) *ws.Conn {
	t.Helper()
	dialer := ws.Dialer{Subprotocols: []string{"otto-room", token}, HandshakeTimeout: 3 * time.Second}
	conn, res, e := dialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws/rooms/"+id, nil)
	if e != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
			res.Body.Close()
		}
		t.Fatalf("actual owned room handshake failed status%d", status)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}
func socketUntil(t *testing.T, c *ws.Conn, match func(map[string]json.RawMessage) bool) map[string]json.RawMessage {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	for i := 0; i < 40; i++ {
		kind, raw, e := c.ReadMessage()
		if e != nil {
			t.Fatal("actual socket event missing", e)
		}
		if kind != ws.TextMessage {
			continue
		}
		var event map[string]json.RawMessage
		if json.Unmarshal(raw, &event) != nil {
			t.Fatal("invalid actual room event")
		}
		if match(event) {
			return event
		}
	}
	t.Fatal("expected room event not found")
	return nil
}
func rawString(raw json.RawMessage) string { var s string; _ = json.Unmarshal(raw, &s); return s }
func TestRootOnlyHTTPMembershipAuthorityAndReconnectUseActualPTY(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-only actual private PTY HTTP/WS")
	}
	f := setup(t)
	ctx := context.Background()
	workspace, e := workspaces.New(f.store).Create(ctx, "Private room HTTP", t.TempDir(), f.owner)
	if e != nil {
		t.Fatal(e)
	}
	provider := "shell"
	row, e := f.service.Manager().Create(ctx, workspace, f.owner, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'rooms-http-ready\n'; while IFS= read -r line; do printf 'rooms-http:%s\n' "$line"; done`}, CWD: &workspace.RootPath, Env: [][2]string{{"HOME", f.home}, {"PATH", "/usr/bin:/bin"}, {"ENV", "/dev/null"}, {"BASH_ENV", "/dev/null"}, {"ZDOTDIR", f.home}}})
	if e != nil {
		t.Fatal(e)
	}
	create := "/api/v1/sessions/" + row.ID + "/room"
	request(t, f, "POST", create, "", `{"name":"Host"}`, 401)
	request(t, f, "POST", create, f.otherToken, `{"name":"Host"}`, 403)
	raw := request(t, f, "POST", create, f.token, `{"name":"Host"}`, 200)
	var host session.Credential
	if e = json.Unmarshal(raw, &host); e != nil {
		t.Fatal(e)
	}
	inviteRaw := request(t, f, "POST", "/api/v1/rooms/"+host.RoomID+"/invites", f.token, `{"role":"viewer"}`, 200)
	var invite session.InviteCredential
	if e = json.Unmarshal(inviteRaw, &invite); e != nil {
		t.Fatal(e)
	}
	join, _ := json.Marshal(map[string]string{"room_id": host.RoomID, "invite": invite.Invite, "name": "Guest"})
	raw = request(t, f, "POST", "/api/v1/room-join", "", string(join), 200)
	var guest session.Credential
	if e = json.Unmarshal(raw, &guest); e != nil {
		t.Fatal(e)
	}
	request(t, f, "POST", "/api/v1/room-join", "", string(join), 401)
	guestSocket := rootSocket(t, f, host.RoomID, guest.Token)
	pending := socketUntil(t, guestSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "snapshot" })
	var pendingRoom map[string]json.RawMessage
	_ = json.Unmarshal(pending["room"], &pendingRoom)
	if len(pendingRoom) != 3 {
		t.Fatal("pending guest projection disclosed extra keys")
	}
	hostSocket := rootSocket(t, f, host.RoomID, host.Token)
	socketUntil(t, hostSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "snapshot" })
	if e = hostSocket.WriteJSON(map[string]any{"type": "admit", "member_id": guest.MemberID, "role": "viewer"}); e != nil {
		t.Fatal(e)
	}
	socketUntil(t, guestSocket, func(e map[string]json.RawMessage) bool {
		var r map[string]json.RawMessage
		_ = json.Unmarshal(e["room"], &r)
		return rawString(e["type"]) == "snapshot" && rawString(r["admission"]) == "admitted"
	})
	if e = guestSocket.WriteJSON(map[string]any{"type": "request_control"}); e != nil {
		t.Fatal(e)
	}
	refusal := socketUntil(t, guestSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "error" })
	if rawString(refusal["code"]) != "forbidden" {
		t.Fatal("viewer control was not refused")
	}
	if e = hostSocket.WriteJSON(map[string]any{"type": "role", "member_id": guest.MemberID, "role": "editor"}); e != nil {
		t.Fatal(e)
	}
	if e = hostSocket.WriteJSON(map[string]any{"type": "grant_control", "member_id": guest.MemberID}); e != nil {
		t.Fatal(e)
	}
	socketUntil(t, hostSocket, func(e map[string]json.RawMessage) bool {
		var r map[string]json.RawMessage
		_ = json.Unmarshal(e["room"], &r)
		return rawString(e["type"]) == "snapshot" && rawString(r["driver_member_id"]) == guest.MemberID
	})
	authority := f.service.Manager().RoomAuthoritySnapshot(row.ID)
	if authority == nil || authority.Driver == nil || *authority.Driver != guest.MemberID {
		t.Fatal("actual manager authority did not follow host grant")
	}
	replacement := rootSocket(t, f, host.RoomID, guest.Token)
	socketUntil(t, replacement, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "snapshot" })
	ended := socketUntil(t, guestSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "ended" })
	if rawString(ended["reason"]) != "Membership ended or reconnected elsewhere" {
		t.Fatal("replaced membership not fenced")
	}
	if e = f.h.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e = f.service.Close(ctx); e != nil {
		t.Fatal(e)
	}
	h := f.service.Manager().LiveHandle(row.ID)
	if h == nil || h.HasExited() {
		t.Fatal("HTTP/room close killed original PTY")
	}
}
