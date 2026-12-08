package sessionhttp

import (
	"bytes"
	"context"
	"encoding/base64"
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

type clientFrame struct {
	kind int
	raw  []byte
	err  error
}
type terminalProbe struct {
	conn   *ws.Conn
	frames chan clientFrame
	done   chan struct{}
}

func probeTerminal(t *testing.T, f fixture, id, token string) *terminalProbe {
	t.Helper()
	dialer := ws.Dialer{Subprotocols: []string{"otto-room", token}, HandshakeTimeout: 3 * time.Second}
	c, res, e := dialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws/rooms/"+id+"/terminal", nil)
	if e != nil {
		if res != nil {
			res.Body.Close()
		}
		t.Fatal("actual terminal upgrade failed")
	}
	p := &terminalProbe{c, make(chan clientFrame, 8), make(chan struct{})}
	stop := make(chan struct{})
	go func() {
		defer close(p.done)
		for {
			kind, raw, e := c.ReadMessage()
			select {
			case p.frames <- clientFrame{kind, raw, e}:
			case <-stop:
				return
			}
			if e != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		c.Close()
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			t.Error("private client reader not joined")
		}
	})
	return p
}
func (p *terminalProbe) send(t *testing.T, value any) {
	t.Helper()
	if e := p.conn.WriteJSON(value); e != nil {
		t.Fatal(e)
	}
}
func (p *terminalProbe) event(t *testing.T, kind string) map[string]json.RawMessage {
	t.Helper()
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	for i := 0; i < 100; i++ {
		select {
		case f := <-p.frames:
			if f.err != nil {
				t.Fatal("actual terminal closed before expected event", f.err)
			}
			if f.kind != ws.TextMessage {
				continue
			}
			var v map[string]json.RawMessage
			if json.Unmarshal(f.raw, &v) != nil {
				t.Fatal("bad terminal JSON")
			}
			if rawString(v["type"]) == kind {
				return v
			}
		case <-deadline.C:
			t.Fatal("terminal event deadline")
		}
	}
	t.Fatal("terminal event not observed")
	return nil
}
func (p *terminalProbe) silent(t *testing.T, duration time.Duration) {
	t.Helper()
	select {
	case f := <-p.frames:
		t.Fatalf("unexpected terminal frame while output paused/coalesced kind%d bytes%d error%v", f.kind, len(f.raw), f.err)
	case <-time.After(duration):
	}
}
func (p *terminalProbe) binaryUntil(t *testing.T, marker string) uint64 {
	t.Helper()
	var collected bytes.Buffer
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case f := <-p.frames:
			if f.err != nil {
				t.Fatal("live terminal output closed", f.err)
			}
			if f.kind != ws.BinaryMessage {
				t.Fatal("expected ordered binary live output")
			}
			collected.Write(f.raw)
			if strings.Contains(collected.String(), marker) {
				return uint64(collected.Len())
			}
		case <-deadline.C:
			t.Fatal("live terminal output deadline")
		}
	}
}
func TestRootOnlyHTTPTerminalViewerPauseResyncCreditAndRealAuthority(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-only actual private PTY terminal protocol")
	}
	f := setup(t)
	ctx := context.Background()
	workspace, e := workspaces.New(f.store).Create(ctx, "Private terminal WS", t.TempDir(), f.owner)
	if e != nil {
		t.Fatal(e)
	}
	provider := "shell"
	row, e := f.service.Manager().Create(ctx, workspace, f.owner, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'terminal-probe-ready\n'; while IFS= read -r line; do printf 'terminal-probe:%s\n' "$line"; done`}, CWD: &workspace.RootPath, Env: [][2]string{{"HOME", f.home}, {"PATH", "/usr/bin:/bin"}, {"ENV", "/dev/null"}, {"BASH_ENV", "/dev/null"}, {"ZDOTDIR", f.home}}})
	if e != nil {
		t.Fatal(e)
	}
	handle := f.service.Manager().LiveHandle(row.ID)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(handle.ScreenSnapshot()), "terminal-probe-ready") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(string(handle.ScreenSnapshot()), "terminal-probe-ready") {
		t.Fatal("private terminal never ready")
	}
	var host session.Credential
	if e = json.Unmarshal(request(t, f, "POST", "/api/v1/sessions/"+row.ID+"/room", f.token, `{"name":"Host"}`, 200), &host); e != nil {
		t.Fatal(e)
	}
	hostSocket := rootSocket(t, f, host.RoomID, host.Token)
	socketUntil(t, hostSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "snapshot" })
	var invite session.InviteCredential
	if e = json.Unmarshal(request(t, f, "POST", "/api/v1/rooms/"+host.RoomID+"/invites", f.token, `{"role":"viewer"}`, 200), &invite); e != nil {
		t.Fatal(e)
	}
	join, _ := json.Marshal(map[string]string{"room_id": host.RoomID, "invite": invite.Invite, "name": "Guest"})
	var guest session.Credential
	if e = json.Unmarshal(request(t, f, "POST", "/api/v1/room-join", "", string(join), 200), &guest); e != nil {
		t.Fatal(e)
	}
	guestSocket := rootSocket(t, f, host.RoomID, guest.Token)
	socketUntil(t, guestSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "snapshot" })
	if e = hostSocket.WriteJSON(map[string]any{"type": "admit", "member_id": guest.MemberID, "role": "viewer"}); e != nil {
		t.Fatal(e)
	}
	socketUntil(t, guestSocket, func(e map[string]json.RawMessage) bool {
		var r map[string]json.RawMessage
		_ = json.Unmarshal(e["room"], &r)
		return rawString(r["admission"]) == "admitted"
	})
	probe := probeTerminal(t, f, host.RoomID, guest.Token)
	probe.event(t, "status")
	probe.event(t, "scrollback")
	authority := f.service.Manager().RoomAuthoritySnapshot(row.ID)
	if authority == nil {
		t.Fatal("room authority absent")
	}
	probe.send(t, map[string]any{"type": "input", "grant_epoch": authority.Epoch, "data": base64.StdEncoding.EncodeToString([]byte("VIEWER-MUST-NOT-WRITE\n"))})
	if rawString(probe.event(t, "error")["code"]) != "forbidden" {
		t.Fatal("viewer wrote without actual grant")
	}
	probe.send(t, map[string]any{"type": "pause"})
	probe.send(t, map[string]any{"type": "snapshot"})
	probe.event(t, "scrollback")
	if e = f.service.Manager().HumanInput(ctx, row.ID, f.owner, false, true, []byte("PAUSED-ROOM-OUTPUT\n")); e != nil {
		t.Fatal(e)
	}
	deadline = time.Now().Add(3 * time.Second)
	for !strings.Contains(string(handle.ScreenSnapshot()), "PAUSED-ROOM-OUTPUT") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(string(handle.ScreenSnapshot()), "PAUSED-ROOM-OUTPUT") {
		t.Fatal("actual paused output absent")
	}
	probe.silent(t, 100*time.Millisecond)
	probe.send(t, map[string]any{"type": "resync", "lines": 1000})
	probe.send(t, map[string]any{"type": "resume"})
	replay := probe.event(t, "scrollback")
	data, e := base64.StdEncoding.DecodeString(rawString(replay["data"]))
	if e != nil || !strings.Contains(string(data), "PAUSED-ROOM-OUTPUT") {
		t.Fatal("recovery snapshot lost actual output")
	}
	probe.silent(t, 100*time.Millisecond)
	for i := 0; i < 3; i++ {
		probe.send(t, map[string]any{"type": "resync", "lines": 1000})
	}
	probe.event(t, "scrollback")
	probe.silent(t, 100*time.Millisecond)
	if e = f.service.Manager().HumanInput(ctx, row.ID, f.owner, false, true, []byte("AFTER-ROOM-RESYNC\n")); e != nil {
		t.Fatal(e)
	}
	probe.binaryUntil(t, "AFTER-ROOM-RESYNC")
	current := f.service.Manager().RoomAuthoritySnapshot(row.ID)
	if current == nil || current.Epoch != authority.Epoch || current.Driver != nil {
		t.Fatal("viewer flow frames changed actual authority")
	}
	probe.send(t, map[string]any{"type": "credit", "window": 1})
	var window uint64
	_ = json.Unmarshal(probe.event(t, "credit")["window"], &window)
	if window != 65536 {
		t.Fatal("credit window not source-clamped")
	}
	probe.send(t, map[string]any{"type": "ack", "bytes": 0})
	if e = hostSocket.WriteJSON(map[string]any{"type": "role", "member_id": guest.MemberID, "role": "editor"}); e != nil {
		t.Fatal(e)
	}
	if e = hostSocket.WriteJSON(map[string]any{"type": "grant_control", "member_id": guest.MemberID}); e != nil {
		t.Fatal(e)
	}
	socketUntil(t, hostSocket, func(e map[string]json.RawMessage) bool {
		var r map[string]json.RawMessage
		_ = json.Unmarshal(e["room"], &r)
		return rawString(r["driver_member_id"]) == guest.MemberID
	})
	current = f.service.Manager().RoomAuthoritySnapshot(row.ID)
	probe.send(t, map[string]any{"type": "input", "grant_epoch": current.Epoch, "data": base64.StdEncoding.EncodeToString([]byte("GRANTED-ROOM-INPUT\n"))})
	probe.binaryUntil(t, "GRANTED-ROOM-INPUT")
	probe.send(t, map[string]any{"type": "input", "grant_epoch": current.Epoch - 1, "data": base64.StdEncoding.EncodeToString([]byte("STALE-MUST-NOT-WRITE\n"))})
	if rawString(probe.event(t, "error")["code"]) != "forbidden" {
		t.Fatal("stale authority not refused")
	}
	if e = f.service.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if e = f.h.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if handle.HasExited() || f.service.Manager().AttachedCount(row.ID) != 0 {
		t.Fatal("room close killed PTY or retained terminal attach")
	}
	text := string(handle.ScreenSnapshot())
	if strings.Contains(text, "VIEWER-MUST-NOT-WRITE") || strings.Contains(text, "STALE-MUST-NOT-WRITE") {
		t.Fatal("refused terminal bytes reached actual process")
	}
}
