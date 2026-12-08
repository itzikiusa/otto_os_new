//go:build (darwin || linux) && cgo

package sessionshttp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/meta"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	socket "otto/internal/websocket"
)

type dormantNativeReadFixture struct {
	f                      *fixture
	row                    sessionmodel.Session
	history                http.Handler
	launchPath, auditPath  string
	launches, audit, state []byte
}

// This reuses the frozen package's actual stdio peer and ordinary real HTTP
// fixture. The shell records every exec attempt before any protocol handshake;
// neither a failed bootstrap nor rejected thread RPC can hide a child launch.
func dormantNativeReadSession(t *testing.T) *dormantNativeReadFixture {
	t.Helper()
	f := setup(t)
	dir := t.TempDir()
	program, launch, audit := filepath.Join(dir, "native-read-peer"), filepath.Join(dir, "launches"), filepath.Join(dir, "wire.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\nprintf 'launch\\n' >> " + resumeShellQuote(launch) + "\nexport OTTO_NATIVE_RESUME_PEER=1\nexport OTTO_NATIVE_RESUME_AUDIT=" + resumeShellQuote(audit) + "\nexec " + resumeShellQuote(exe) + " '-test.run=^TestNativeHTTPResumeStdioPeer$'\n"
	if err = os.WriteFile(program, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	f.registry.Reload(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}}})
	created := f.call(t, "owner", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"codex","meta":{"agent_transport":"codex_app_server"}}`)
	expect(t, created, 200)
	var row sessionmodel.Session
	if err = json.Unmarshal(created.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	ctl := resumeControl(t, f, row.ID)
	epoch, ok := ctl["epoch"].(string)
	if !ok || epoch == "0" {
		t.Fatal("native bootstrap did not expose its actual epoch", ctl)
	}
	attached := f.call(t, "owner", "POST", "/api/v1/sessions/"+row.ID+"/control/attach", `{"epoch":"`+epoch+`"}`)
	expect(t, attached, 200)
	if err = f.manager.Suspend(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	row, err = f.repo.Get(context.Background(), row.ID)
	if err != nil || row.Status != sessionmodel.Reconnectable || row.ProviderSessionID == nil || *row.ProviderSessionID != resumeNativeThread || f.manager.IsLive(row.ID) || f.manager.LiveHandle(row.ID) != nil {
		t.Fatal("fixture is not a dormant owned native session with acknowledged known thread", row, err)
	}
	out := &dormantNativeReadFixture{f: f, row: row, history: resumeHistoryHandler(t, f), launchPath: launch, auditPath: audit}
	out.launches, err = os.ReadFile(launch)
	if err != nil || string(out.launches) != "launch\n" {
		t.Fatal("actual initial child launch was not witnessed", err, string(out.launches))
	}
	out.audit, err = os.ReadFile(audit)
	if err != nil {
		t.Fatal(err)
	}
	var wire []resumeNativeWire
	if err = json.Unmarshal(out.audit, &wire); err != nil || len(wire) != 1 || wire[0].Method != "thread/start" {
		t.Fatal("known thread was not established by the real peer", string(out.audit), err)
	}
	state, err := f.repo.NativeState(context.Background(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	out.state, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func (f *dormantNativeReadFixture) assertQuiet(t *testing.T) {
	t.Helper()
	launches, err := os.ReadFile(f.launchPath)
	if err != nil || !bytes.Equal(launches, f.launches) {
		t.Errorf("native read/attach launched a provider child: before=%q after=%q err=%v", f.launches, launches, err)
	}
	audit, err := os.ReadFile(f.auditPath)
	if err != nil || !bytes.Equal(audit, f.audit) {
		t.Errorf("native read/attach dispatched protocol RPC: before=%s after=%s err=%v", f.audit, audit, err)
	}
	row, err := f.f.repo.Get(context.Background(), f.row.ID)
	if err != nil || row.Status != f.row.Status || row.ProviderSessionID == nil || *row.ProviderSessionID != *f.row.ProviderSessionID || f.f.manager.IsLive(f.row.ID) || f.f.manager.LiveHandle(f.row.ID) != nil {
		t.Errorf("native maintenance changed dormant transport/status/thread: %+v err=%v live=%v", row, err, f.f.manager.IsLive(f.row.ID))
	}
	state, err := f.f.repo.NativeState(context.Background(), f.row.ID)
	if err != nil {
		t.Error(err)
		return
	}
	raw, err := json.Marshal(state)
	if err != nil || !bytes.Equal(raw, f.state) {
		t.Errorf("native read/attach changed durable epoch/revision/turn/authority state: before=%s after=%s err=%v", f.state, raw, err)
	}
}
func (f *dormantNativeReadFixture) request(t *testing.T, method, path, user string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	request := httptest.NewRequest(method, path, nil).WithContext(ctx)
	request.Header.Set("X-Fixture-User", user)
	for i := 0; i < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	out := httptest.NewRecorder()
	f.history.ServeHTTP(out, request)
	return out
}

func TestNativeDormantTranscriptReadMaintenanceNeverLaunchesProvider(t *testing.T) {
	for _, suffix := range []string{"", "?view=false"} {
		name := "default"
		if suffix != "" {
			name = "explicit_false"
		}
		t.Run(name, func(t *testing.T) {
			f := dormantNativeReadSession(t)
			prefix := "/api/v1/sessions/" + f.row.ID + "/transcript"
			// Existing ordinary authorization is still applied before maintenance.
			for _, who := range []struct {
				user   string
				status int
			}{{"", 401}, {"outsider", 403}} {
				out := f.request(t, "POST", prefix+"/touch"+suffix, who.user)
				if out.Code != who.status {
					t.Fatalf("maintenance auth %s status=%d body=%s", who.user, out.Code, out.Body.String())
				}
				f.assertQuiet(t)
			}
			restricted := f.request(t, "POST", prefix+"/touch"+suffix, "owner", "X-Fixture-MCP", "yes")
			if restricted.Code != 403 {
				t.Fatal("MCP credential reached ordinary transcript maintenance", restricted.Code)
			}
			f.assertQuiet(t)
			for _, method := range []string{"GET", "HEAD"} {
				out := f.request(t, method, prefix, "owner")
				if out.Code != 200 {
					t.Fatalf("native history %s=%d %s", method, out.Code, out.Body.String())
				}
				if method == "HEAD" && out.Body.Len() != 0 {
					t.Fatal("HEAD emitted transcript body")
				}
				if method == "GET" {
					var view transcript.Transcript
					if err := json.Unmarshal(out.Body.Bytes(), &view); err != nil || view.SessionID == nil || *view.SessionID != resumeNativeThread {
						t.Fatal("history lost acknowledged native identity", out.Body.String(), err)
					}
				}
				f.assertQuiet(t)
			}
			viewed := f.request(t, "POST", prefix+"/touch?view=true", "owner")
			if viewed.Code != 204 {
				t.Fatal("view-only maintenance changed existing no-live response", viewed.Code, viewed.Body.String())
			}
			f.assertQuiet(t)
			workspace := f.request(t, "POST", "/api/v1/workspaces/"+f.row.WorkspaceID+"/transcript/touch", "owner")
			if workspace.Code != 200 || workspace.Body.String() != `{"armed":0}` {
				t.Fatal("workspace touch armed dormant native transport", workspace.Code, workspace.Body.String())
			}
			f.assertQuiet(t)
			out := f.request(t, "POST", prefix+"/touch"+suffix, "owner")
			// Check the forbidden side effect first, independent of a later resolver's
			// status. A conflict response must not conceal an already launched child.
			f.assertQuiet(t)
			if out.Code != 204 {
				t.Errorf("dormant transcript maintenance status=%d body=%s", out.Code, out.Body.String())
			}
		})
	}
}

func TestNativeDormantTerminalAttachAndRawInputNeverLaunchProvider(t *testing.T) {
	for _, input := range []bool{false, true} {
		name := "attach"
		if input {
			name = "view_raw_input"
		}
		t.Run(name, func(t *testing.T) {
			f := dormantNativeReadSession(t)
			ar := auth.New(f.f.store)
			token, _, err := ar.IssueAPIToken(context.Background(), f.f.users["owner"].ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			roles := access.NewRoleChecker(f.f.store)
			if _, err = ar.Authenticate(context.Background(), token); err != nil {
				t.Fatal("real owner credential invalid", err)
			}
			if err = roles.Check(context.Background(), f.f.users["owner"], f.row.WorkspaceID, auth.Editor); err != nil {
				t.Fatal("real owner role invalid", err)
			}
			policy, err := socket.NewTerminalPolicy(socket.TerminalPolicyConfig{Authenticator: ar, Roles: roles, Sessions: f.f.manager, Throttle: authhttp.NewLimits(nil), CheckResource: resourceaccess.New(f.f.store).Check})
			if err != nil {
				t.Fatal(err)
			}
			reauth := socket.NewReauthRegistry()
			t.Cleanup(reauth.Close)
			terminal, err := socket.NewTerminal(socket.TerminalConfig{Policy: policy, Manager: f.f.manager, Reauth: reauth, ResourceBound: resourceaccess.ResourceBound})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(terminal.Close)
			finished := make(chan struct{}, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer func() { finished <- struct{}{} }()
				terminal.ServeSession(w, r, f.row.ID)
			}))
			t.Cleanup(server.Close)
			base := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/term/" + f.row.ID
			if input {
				base += "?view=true"
			}
			denied, response, err := (&ws.Dialer{HandshakeTimeout: 8 * time.Second}).Dial(base, nil)
			if denied != nil {
				denied.Close()
				t.Fatal("anonymous native terminal upgraded")
			}
			if err == nil || response == nil || response.StatusCode != 401 {
				if response != nil {
					response.Body.Close()
				}
				t.Fatal("terminal authentication was bypassed", response, err)
			}
			response.Body.Close()
			select {
			case <-finished:
			case <-time.After(8 * time.Second):
				t.Fatal("denied terminal request did not join")
			}
			f.assertQuiet(t)
			conn, response, err := (&ws.Dialer{HandshakeTimeout: 8 * time.Second, Subprotocols: []string{socket.BearerSubprotocol, token}}).Dial(base, nil)
			if err != nil {
				if response == nil {
					t.Fatal("no actual native terminal rejection response", err)
				}
				raw, _ := io.ReadAll(io.LimitReader(response.Body, 16384))
				response.Body.Close()
				text := strings.ToLower(string(raw))
				if response.StatusCode < 400 || response.StatusCode >= 500 || !(strings.Contains(text, "native") || strings.Contains(text, "unsupported") || strings.Contains(text, "transport")) {
					t.Fatal("terminal failed before its authorized unsupported-native boundary", response.StatusCode, string(raw), err)
				}
			} else {
				conn.SetReadDeadline(time.Now().Add(8 * time.Second))
				if input {
					_ = conn.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString([]byte("must-not-resume-native\n")), "user": true})
				}
				_ = conn.WriteJSON(map[string]any{"type": "probe", "id": 7301})
				rejected := false
				for frame := 0; frame < 12; frame++ {
					kind, raw, readErr := conn.ReadMessage()
					if readErr != nil {
						var closed *ws.CloseError
						if errors.As(readErr, &closed) && closed.Code != ws.CloseAbnormalClosure && closed.Code != ws.CloseNoStatusReceived {
							rejected = true
							break
						}
						t.Error("no explicit native terminal rejection", readErr)
						break
					}
					if kind != ws.TextMessage {
						t.Error("native terminal emitted PTY binary output")
						continue
					}
					var body map[string]any
					if err = json.Unmarshal(raw, &body); err != nil {
						t.Error(err)
						break
					}
					switch body["type"] {
					case "error":
						rejected = true
					case "grid", "snapshot", "output":
						t.Error("native transport exposed raw PTY/grid state", string(raw))
					case "probe_ack":
						if !rejected {
							t.Error("native terminal accepted raw attachment/input before unsupported rejection")
						}
					}
					if rejected || body["type"] == "probe_ack" {
						break
					}
				}
				if !rejected {
					t.Error("native terminal was not explicitly rejected")
				}
				conn.Close()
			}
			terminal.Close()
			reauth.Close()
			select {
			case <-finished:
			case <-time.After(8 * time.Second):
				t.Fatal("terminal request/input workers were not joined")
			}
			f.assertQuiet(t)
		})
	}
}

// Positive PTY controls constrain the eventual native-only fix: ordinary shell
// attachment still resumes, and view-mode user input still wakes before typing.
func TestNativeReadAttachFixPreservesOrdinaryPTYWakeAndAuthority(t *testing.T) {
	for _, view := range []bool{false, true} {
		name := "attach_resumes"
		if view {
			name = "view_input_wakes"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			dir := t.TempDir()
			program, launch, input := filepath.Join(dir, "owned-shell"), filepath.Join(dir, "launches"), filepath.Join(dir, "input")
			script := "#!/bin/sh\nprintf 'launch\\n' >> " + resumeShellQuote(launch) + "\nstty -echo\nprintf 'pty-ready\\n'\nwhile IFS= read -r line; do printf '%s\\n' \"$line\" >> " + resumeShellQuote(input) + "; done\n"
			if err := os.WriteFile(program, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			f.registry.Reload(map[string]meta.ProviderOverride{"shell": {Cmd: program, Args: []string{}}})
			created := f.call(t, "owner", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"shell"}`)
			expect(t, created, 200)
			var row sessionmodel.Session
			if err := json.Unmarshal(created.Body.Bytes(), &row); err != nil {
				t.Fatal(err)
			}
			wait := func(check func() bool) {
				t.Helper()
				deadline := time.Now().Add(8 * time.Second)
				for !check() {
					if time.Now().After(deadline) {
						t.Fatal("owned real PTY readiness timed out")
					}
					time.Sleep(time.Millisecond)
				}
			}
			wait(func() bool {
				h := f.manager.LiveHandle(row.ID)
				return h != nil && strings.Contains(string(h.Scrollback(100)), "pty-ready")
			})
			if raw, err := os.ReadFile(launch); err != nil || string(raw) != "launch\n" {
				t.Fatal("initial real PTY child not witnessed", string(raw), err)
			}
			if err := f.manager.Suspend(context.Background(), row.ID); err != nil {
				t.Fatal(err)
			}
			if f.manager.IsLive(row.ID) {
				t.Fatal("PTY fixture did not become dormant")
			}
			ar := auth.New(f.store)
			token, _, err := ar.IssueAPIToken(context.Background(), f.users["owner"].ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := socket.NewTerminalPolicy(socket.TerminalPolicyConfig{Authenticator: ar, Roles: access.NewRoleChecker(f.store), Sessions: f.manager, Throttle: authhttp.NewLimits(nil), CheckResource: resourceaccess.New(f.store).Check})
			if err != nil {
				t.Fatal(err)
			}
			reauth := socket.NewReauthRegistry()
			t.Cleanup(reauth.Close)
			terminal, err := socket.NewTerminal(socket.TerminalConfig{Policy: policy, Manager: f.manager, Reauth: reauth, ResourceBound: resourceaccess.ResourceBound})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(terminal.Close)
			finished := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer func() { finished <- struct{}{} }()
				terminal.ServeSession(w, r, row.ID)
			}))
			t.Cleanup(server.Close)
			url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/term/" + row.ID
			if view {
				url += "?view=true"
			}
			conn, response, err := (&ws.Dialer{HandshakeTimeout: 8 * time.Second, Subprotocols: []string{socket.BearerSubprotocol, token}}).Dial(url, nil)
			if err != nil {
				if response != nil {
					response.Body.Close()
				}
				t.Fatal("ordinary PTY attach rejected", err)
			}
			conn.SetReadDeadline(time.Now().Add(8 * time.Second))
			probe := func(id int) {
				t.Helper()
				if err := conn.WriteJSON(map[string]any{"type": "probe", "id": id}); err != nil {
					t.Fatal(err)
				}
				for frame := 0; frame < 30; frame++ {
					kind, raw, err := conn.ReadMessage()
					if err != nil {
						t.Fatal(err)
					}
					if kind != ws.TextMessage {
						continue
					}
					var body map[string]any
					if err = json.Unmarshal(raw, &body); err != nil {
						t.Fatal(err)
					}
					if body["type"] == "error" {
						t.Fatal("ordinary PTY rejected", string(raw))
					}
					if body["type"] == "probe_ack" && body["id"] == float64(id) {
						return
					}
				}
				t.Fatal("ordinary PTY probe did not reach socket loop")
			}
			probe(1)
			if view {
				if f.manager.IsLive(row.ID) {
					t.Fatal("ordinary PTY view-only attach woke process")
				}
				if err = conn.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString([]byte("wake-key\n")), "user": true}); err != nil {
					t.Fatal(err)
				}
				probe(2)
			}
			wait(func() bool {
				raw, _ := os.ReadFile(launch)
				return f.manager.IsLive(row.ID) && f.manager.LiveHandle(row.ID) != nil && string(raw) == "launch\nlaunch\n"
			})
			if err = conn.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString([]byte("delivered-once\n")), "user": true}); err != nil {
				t.Fatal(err)
			}
			probe(3)
			wait(func() bool { raw, _ := os.ReadFile(input); return string(raw) == "delivered-once\n" })
			conn.Close()
			terminal.Close()
			reauth.Close()
			select {
			case <-finished:
			case <-time.After(8 * time.Second):
				t.Fatal("ordinary PTY socket/input owners were not joined")
			}
			if !f.manager.IsLive(row.ID) {
				t.Fatal("ordinary disconnect killed resumed PTY")
			}
		})
	}
}

func TestNativeReadAttachFixPreservesResumablePTYTranscriptTouch(t *testing.T) {
	f := setup(t)
	dir := t.TempDir()
	program, launch, args := filepath.Join(dir, "owned-pty"), filepath.Join(dir, "launches"), filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf 'launch\\n' >> " + resumeShellQuote(launch) + "\nprintf '%s\\n' \"$*\" >> " + resumeShellQuote(args) + "\nstty -echo\nprintf 'pty-touch-ready\\n'\nwhile IFS= read -r line; do :; done\n"
	if err := os.WriteFile(program, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	f.registry.Reload(map[string]meta.ProviderOverride{"claude": {Cmd: program, Args: []string{"--session-id", "{sid}"}, ResumeArgs: []string{"--resume", "{sid}"}}})
	created := f.call(t, "owner", "POST", "/api/v1/workspaces/"+f.ws.ID+"/sessions", `{"kind":"agent","provider":"claude"}`)
	expect(t, created, 200)
	var row sessionmodel.Session
	if err := json.Unmarshal(created.Body.Bytes(), &row); err != nil || row.ProviderSessionID == nil {
		t.Fatal("ordinary resumable PTY identity missing", created.Body.String(), err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		h := f.manager.LiveHandle(row.ID)
		if h != nil && strings.Contains(string(h.Scrollback(100)), "pty-touch-ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ordinary PTY did not initialize")
		}
		time.Sleep(time.Millisecond)
	}
	if err := f.manager.Suspend(context.Background(), row.ID); err != nil {
		t.Fatal(err)
	}
	if f.manager.IsLive(row.ID) {
		t.Fatal("ordinary resumable PTY was not dormant")
	}
	history := resumeHistoryHandler(t, f)
	request := httptest.NewRequest("POST", "/api/v1/sessions/"+row.ID+"/transcript/touch", nil)
	request.Header.Set("X-Fixture-User", "owner")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	request = request.WithContext(ctx)
	out := httptest.NewRecorder()
	history.ServeHTTP(out, request)
	if out.Code != 204 && out.Code != 409 {
		t.Fatal("ordinary transcript maintenance failed before its existing resolver boundary", out.Code, out.Body.String())
	}
	argsMatch := func(raw []byte) bool {
		lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if len(lines) != 2 {
			return false
		}
		first, second := strings.Fields(lines[0]), strings.Fields(lines[1])
		return len(first) >= 2 && len(second) >= 2 && first[0] == "--session-id" && first[1] == *row.ProviderSessionID && second[0] == "--resume" && second[1] == *row.ProviderSessionID
	}
	deadline = time.Now().Add(8 * time.Second)
	for {
		raw, _ := os.ReadFile(launch)
		seen, _ := os.ReadFile(args)
		if f.manager.IsLive(row.ID) && f.manager.LiveHandle(row.ID) != nil && string(raw) == "launch\nlaunch\n" && argsMatch(seen) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native-only maintenance fix suppressed ordinary PTY resume", out.Code, out.Body.String())
		}
		time.Sleep(time.Millisecond)
	}
	got, err := os.ReadFile(args)
	if err != nil || !argsMatch(got) {
		t.Fatal("ordinary PTY resume changed its actual provider identity/argv", string(got), err)
	}
}
