package sessionhttp

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	ws "github.com/gorilla/websocket"
	"os"
	"otto/internal/pty"
	"otto/internal/rooms/session"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func recapState(t *testing.T, conn *ws.Conn, state string) map[string]json.RawMessage {
	t.Helper()
	event := socketUntil(t, conn, func(event map[string]json.RawMessage) bool {
		if rawString(event["type"]) != "snapshot" {
			return false
		}
		var room map[string]json.RawMessage
		_ = json.Unmarshal(event["room"], &room)
		var capture map[string]json.RawMessage
		_ = json.Unmarshal(room["recap"], &capture)
		return rawString(capture["state"]) == state
	})
	var room map[string]json.RawMessage
	_ = json.Unmarshal(event["room"], &room)
	var capture map[string]json.RawMessage
	_ = json.Unmarshal(room["recap"], &capture)
	return capture
}
func pcm100ms() []byte {
	b := make([]byte, 3244)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], 3236)
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], 3200)
	return b
}
func TestRootOnlyHTTPRecapConsentAudioFinalizationUsesActualPTYAndRecognizer(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_PRIVATE_PTY") != "1" {
		t.Skip("root-only actual private PTY/recognizer HTTP")
	}
	f := setup(t)
	ctx := context.Background()
	tools := t.TempDir()
	if e := os.WriteFile(filepath.Join(tools, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", tools)
	t.Setenv("HOME", f.home)
	workspace, e := workspaces.New(f.store).Create(ctx, "Private recap HTTP", t.TempDir(), f.owner)
	if e != nil {
		t.Fatal(e)
	}
	provider := "shell"
	row, e := f.service.Manager().Create(ctx, workspace, f.owner, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `printf 'recap-http-ready\n'; while IFS= read -r line; do printf 'recap-http:%s\n' "$line"; done`}, CWD: &workspace.RootPath, Env: [][2]string{{"HOME", f.home}, {"PATH", "/usr/bin:/bin"}, {"ENV", "/dev/null"}, {"BASH_ENV", "/dev/null"}, {"ZDOTDIR", f.home}}})
	if e != nil {
		t.Fatal(e)
	}
	handle := f.service.Manager().LiveHandle(row.ID)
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
	if e = f.service.Manager().HumanInput(ctx, row.ID, f.owner, false, true, []byte("PRECAP-MUST-NOT-BE-BACKFILLED\n")); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(handle.ScreenSnapshot()), "PRECAP-MUST-NOT-BE-BACKFILLED") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(string(handle.ScreenSnapshot()), "PRECAP-MUST-NOT-BE-BACKFILLED") {
		t.Fatal("actual pre-capture output absent")
	}
	create := "/api/v1/rooms/" + host.RoomID + "/recaps"
	request(t, f, "POST", create, f.token, `{}`, 409)
	raw := request(t, f, "POST", create, f.token, `{"allow_unavailable_speech":true}`, 200)
	var metadata struct {
		ID string `json:"id"`
	}
	if e = json.Unmarshal(raw, &metadata); e != nil || metadata.ID == "" {
		t.Fatal("actual archive missing")
	}
	detailPath := "/api/v1/room-recaps/" + metadata.ID
	request(t, f, "GET", detailPath, f.otherToken, "", 403)
	if e = hostSocket.WriteJSON(map[string]any{"type": "recap_start", "epoch": 1}); e != nil {
		t.Fatal(e)
	}
	if rawString(socketUntil(t, hostSocket, func(e map[string]json.RawMessage) bool { return rawString(e["type"]) == "error" })["code"]) != "forbidden" {
		t.Fatal("capture started before consent")
	}
	for _, conn := range []*ws.Conn{hostSocket, guestSocket} {
		if e = conn.WriteJSON(map[string]any{"type": "recap_consent", "epoch": 1, "allow": true}); e != nil {
			t.Fatal(e)
		}
	}
	recapState(t, hostSocket, "ready")
	if e = hostSocket.WriteJSON(map[string]any{"type": "recap_start", "epoch": 1}); e != nil {
		t.Fatal(e)
	}
	recapState(t, hostSocket, "capturing")
	if e = guestSocket.WriteJSON(map[string]any{"type": "chat", "text": "captured private fixture chat", "nonce": "captured-once"}); e != nil {
		t.Fatal(e)
	}
	if e = f.service.Manager().HumanInput(ctx, row.ID, f.owner, false, true, []byte("RECAP-ACTIVE-PTY\n")); e != nil {
		t.Fatal(e)
	}
	deadline = time.Now().Add(4 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		raw = request(t, f, "GET", detailPath, f.token, "", 200)
		var value struct {
			Events []struct {
				Payload map[string]json.RawMessage `json:"payload"`
			} `json:"events"`
		}
		_ = json.Unmarshal(raw, &value)
		chat, terminal := false, false
		for _, event := range value.Events {
			switch rawString(event.Payload["type"]) {
			case "chat":
				chat = true
			case "terminal":
				b, e := base64.StdEncoding.DecodeString(rawString(event.Payload["data_base64"]))
				if e != nil {
					t.Fatal(e)
				}
				if strings.Contains(string(b), "PRECAP-MUST-NOT-BE-BACKFILLED") {
					t.Fatal("pre-consent terminal history was captured")
				}
				terminal = terminal || strings.Contains(string(b), "RECAP-ACTIVE-PTY")
			}
		}
		if chat && terminal {
			found = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !found {
		t.Fatal("actual chat/terminal did not reach archive")
	}
	if e = guestSocket.WriteJSON(map[string]any{"type": "recap_consent", "epoch": 1, "allow": false}); e != nil {
		t.Fatal(e)
	}
	recapState(t, hostSocket, "paused")
	request(t, f, "POST", detailPath+"/gap", f.token, `{"capture_epoch":1,"kind":"speech","member_id":null,"source_id":null,"reason":"stale upload"}`, 403)
	recognizer := filepath.Join(tools, "private-whisper")
	script := "#!/bin/sh\nwhile [ \"$#\" -gt 0 ]; do\n if [ \"$1\" = \"--output-file\" ]; then shift; out=\"$1\"; fi\n shift\ndone\n/bin/sleep 1\nprintf '%s' '{\"transcription\":[{\"text\":\"Final accepted words\",\"offsets\":{\"from\":0,\"to\":100}}]}' > \"$out.json\"\n"
	if e = os.WriteFile(recognizer, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	model := filepath.Join(tools, "private-model.bin")
	if e = os.WriteFile(model, []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	config, _ := json.Marshal(map[string]any{"whisper_executable": recognizer, "whisper_model": model, "language": "en", "threads": 1})
	request(t, f, "PUT", "/api/v1/room-recap-settings", f.token, string(config), 200)
	for _, conn := range []*ws.Conn{hostSocket, guestSocket} {
		if e = conn.WriteJSON(map[string]any{"type": "recap_consent", "epoch": 2, "allow": true}); e != nil {
			t.Fatal(e)
		}
	}
	recapState(t, hostSocket, "ready")
	if e = hostSocket.WriteJSON(map[string]any{"type": "recap_start", "epoch": 2}); e != nil {
		t.Fatal(e)
	}
	recapState(t, hostSocket, "capturing")
	if e = hostSocket.WriteJSON(map[string]any{"type": "audio", "joined": true, "muted": false}); e != nil {
		t.Fatal(e)
	}
	audio := socketUntil(t, hostSocket, func(event map[string]json.RawMessage) bool {
		var room struct {
			Members []session.MemberView `json:"members"`
		}
		_ = json.Unmarshal(event["room"], &room)
		for _, m := range room.Members {
			if m.ID == host.MemberID && m.AudioJoined && !m.Muted {
				return true
			}
		}
		return false
	})
	var audioRoom struct {
		Members    []session.MemberView `json:"members"`
		AudioEpoch uint64               `json:"audio_epoch"`
	}
	_ = json.Unmarshal(audio["room"], &audioRoom)
	var generation uint64
	for _, m := range audioRoom.Members {
		if m.ID == host.MemberID {
			generation = m.Generation
		}
	}
	if e = hostSocket.WriteJSON(map[string]any{"type": "audio_applied", "epoch": audioRoom.AudioEpoch}); e != nil {
		t.Fatal(e)
	}
	post := func(epoch, gen, sequence uint64, status int) []byte {
		body, _ := json.Marshal(map[string]any{"capture_epoch": epoch, "member_id": host.MemberID, "member_generation": gen, "sequence": sequence, "offset_ms": 0, "duration_ms": 100, "wav_base64": base64.StdEncoding.EncodeToString(pcm100ms())})
		return request(t, f, "POST", detailPath+"/audio", f.token, string(body), status)
	}
	post(2, generation, 1, 200)
	if !strings.Contains(string(post(2, generation, 1, 409)), "Duplicate") {
		t.Fatal("replay refusal came from a different gate")
	}
	post(2, generation+1, 2, 403)
	post(1, generation, 2, 403)
	if e = hostSocket.WriteJSON(map[string]any{"type": "recap_stop"}); e != nil {
		t.Fatal(e)
	}
	finalizing := recapState(t, hostSocket, "finalizing")
	var pending uint32
	_ = json.Unmarshal(finalizing["pending_jobs"], &pending)
	if pending == 0 {
		t.Fatal("Stop did not retain accepted work")
	}
	request(t, f, "POST", detailPath+"/gap", f.token, `{"capture_epoch":2,"kind":"speech","member_id":null,"source_id":null,"reason":"new during finalization"}`, 403)
	recapState(t, hostSocket, "stopped")
	finished := request(t, f, "GET", detailPath, f.token, "", 200)
	if !strings.Contains(string(finished), `"text":"Final accepted words"`) {
		t.Fatal("accepted final speech missing from actual archive")
	}
	request(t, f, "DELETE", "/api/v1/rooms/"+host.RoomID, f.token, "", 204)
	request(t, f, "GET", detailPath, f.token, "", 200)
	request(t, f, "GET", detailPath+"/export", f.token, "", 200)
	if handle.HasExited() {
		t.Fatal("ending room killed shared process")
	}
}
