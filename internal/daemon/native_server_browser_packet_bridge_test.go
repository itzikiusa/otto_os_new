//go:build (darwin || linux) && cgo

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browser"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const serverBridgeThread = "11111111-1111-4111-8111-111111111111"
const serverBridgeTurn = "019a2a0a-0000-7000-8000-000000000001"

type serverBridgeWire struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func TestServerNativeBridgeStdioPeer(t *testing.T) {
	if os.Getenv("OTTO_NATIVE_PUBLIC_PEER") != "server-bridge" {
		return
	}
	time.AfterFunc(20*time.Second, func() { os.Exit(74) })
	if e := runServerBridgePeer(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(73)
	}
	os.Exit(0)
}
func runServerBridgePeer() error {
	reader := bufio.NewReader(os.Stdin)
	send := func(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }
	read := func() (serverBridgeWire, error) {
		var frame serverBridgeWire
		line, e := reader.ReadBytes('\n')
		if e != nil {
			return frame, e
		}
		e = json.Unmarshal(line, &frame)
		return frame, e
	}
	frame, e := read()
	if e != nil {
		return e
	}
	if frame.Method != "initialize" {
		return errors.New("initialize must be first")
	}
	if e = send(map[string]any{"id": frame.ID, "result": map[string]any{"userAgent": "public-native-fixture"}}); e != nil {
		return e
	}
	frame, e = read()
	if e != nil {
		return e
	}
	if frame.Method != "initialized" || len(frame.ID) != 0 {
		return errors.New("initialized notification missing")
	}
	audit := os.Getenv("OTTO_NATIVE_PUBLIC_AUDIT")
	requests := []serverBridgeWire{}
	for {
		frame, e = read()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		requests = append(requests, frame)
		bytes, e := json.Marshal(requests)
		if e != nil {
			return e
		}
		if e = os.WriteFile(audit, bytes, 0600); e != nil {
			return e
		}
		switch frame.Method {
		case "thread/start":
			cwd, _ := os.Getwd()
			reply := map[string]any{"approvalPolicy": "untrusted", "approvalsReviewer": "user", "cwd": cwd, "model": "fixture-model", "modelProvider": "openai", "sandbox": map[string]any{"type": "readOnly", "networkAccess": false}, "thread": map[string]any{"id": serverBridgeThread, "cliVersion": "0.165.0", "createdAt": int64(1793188800), "updatedAt": int64(1793188800), "cwd": cwd, "ephemeral": false, "modelProvider": "openai", "preview": "", "projectId": nil, "sessionId": serverBridgeThread, "source": "appServer", "status": map[string]any{"type": "idle"}, "turns": []any{}}}
			if e = send(map[string]any{"id": frame.ID, "result": reply}); e != nil {
				return e
			}
		case "turn/start":
			var p struct {
				ThreadID string `json:"threadId"`
				Input    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"input"`
			}
			if e = json.Unmarshal(frame.Params, &p); e != nil {
				return e
			}
			if p.ThreadID != serverBridgeThread || len(p.Input) != 1 || p.Input[0].Type != "text" || p.Input[0].Text == "" {
				return errors.New("HTTP did not preserve typed native turn input")
			}
			turn := map[string]any{"id": serverBridgeTurn, "status": "inProgress", "items": []any{}}
			if e = send(map[string]any{"method": "turn/started", "params": map[string]any{"threadId": serverBridgeThread, "turn": turn}}); e != nil {
				return e
			}
			if e = send(map[string]any{"id": frame.ID, "result": map[string]any{"turn": turn}}); e != nil {
				return e
			}
		case "turn/interrupt":
			var p struct {
				ThreadID string `json:"threadId"`
				TurnID   string `json:"turnId"`
			}
			if e = json.Unmarshal(frame.Params, &p); e != nil {
				return e
			}
			if p.ThreadID != serverBridgeThread || p.TurnID != serverBridgeTurn {
				return errors.New("HTTP interrupt changed captured native identity")
			}
			if e = send(map[string]any{"id": frame.ID, "result": map[string]any{}}); e != nil {
				return e
			}

		default:
			return fmt.Errorf("unexpected automatic/native RPC %q", frame.Method)
		}
	}
}

func serverBridgeQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func serverBridgeFixture(t *testing.T, attach bool) (*bootFixture, string, string, sessionmodel.Session, string) {
	t.Helper()
	dir := t.TempDir()
	program, audit := filepath.Join(dir, "native-bridge-peer"), filepath.Join(dir, "rpc.json")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	script := "#!/bin/sh\nexport OTTO_NATIVE_PUBLIC_PEER=server-bridge\nexport OTTO_NATIVE_PUBLIC_AUDIT=" + serverBridgeQuote(audit) + "\nexec " + serverBridgeQuote(exe) + " '-test.run=^TestServerNativeBridgeStdioPeer$'\n"
	if e = os.WriteFile(program, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	var app atomic.Pointer[application]
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner := app.Load()
		if owner == nil {
			http.Error(w, "fixture not ready", 503)
			return
		}
		owner.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(backend.Close)
	f := integrated(t, func(store *state.Store, o *BootOptions) {
		o.apiOrigin = backend.URL
		o.Secrets = secrets.NewFileStore(t.TempDir())
		o.ProviderHost.ResolvesOnPath = func(path string) bool { return path == program }
		raw, _ := json.Marshal(map[string]meta.ProviderOverride{"codex": {Cmd: program, Args: []string{}, ResumeArgs: []string{}}})
		if e := settings.New(store).Put(context.Background(), "providers", raw); e != nil {
			t.Fatal(e)
		}
	})
	app.Store(f.app)
	owner, token := seedAccount(t, f, "native-bridge-owner", false)
	ws, e := workspaces.New(f.store).Create(context.Background(), "native bridge", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	// Actual feature grants are configured via their supported invalidating API.
	// The caller remains non-root and each bridge applies its real target policy.
	if e = f.app.grants.SetGrants(context.Background(), owner.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}, {Feature: access.Browser, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/sessions", `{"kind":"agent","provider":"codex","meta":{"agent_transport":"codex_app_server"}}`, token, nil)
	status(t, w, 200)
	var row sessionmodel.Session
	if e = json.Unmarshal(w.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	if !f.app.sessions.IsLive(row.ID) || f.app.sessions.LiveHandle(row.ID) != nil {
		t.Fatal("fixture did not acquire real native manager without PTY")
	}
	if attach {
		w = call(t, f.app.handler, "GET", "/api/v1/sessions/"+row.ID+"/control", "", token, nil)
		status(t, w, 200)
		var c struct {
			Epoch string `json:"epoch"`
		}
		if e = json.Unmarshal(w.Body.Bytes(), &c); e != nil || c.Epoch == "" {
			t.Fatal(w.Body.String(), e)
		}
		status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/"+row.ID+"/control/attach", `{"epoch":"`+c.Epoch+`"}`, token, nil), 200)
	}
	return f, token, ws.ID, row, audit
}
func serverBridgeRequests(t *testing.T, audit string) []serverBridgeWire {
	t.Helper()
	raw, e := os.ReadFile(audit)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		t.Fatal(e)
	}
	var rows []serverBridgeWire
	if e = json.Unmarshal(raw, &rows); e != nil {
		t.Fatal(e)
	}
	return rows
}
func assertServerBridgeTurn(t *testing.T, audit string, fragments ...string) {
	t.Helper()
	rows := serverBridgeRequests(t, audit)
	if len(rows) != 2 || rows[0].Method != "thread/start" || rows[1].Method != "turn/start" {
		t.Fatalf("public bridge must send one typed turn on attached thread, never raw input/implicit resume: %+v", rows)
	}
	var p struct {
		Thread string                        `json:"threadId"`
		Input  []struct{ Type, Text string } `json:"input"`
	}
	if e := json.Unmarshal(rows[1].Params, &p); e != nil {
		t.Fatal(e)
	}
	if p.Thread != serverBridgeThread || len(p.Input) != 1 || p.Input[0].Type != "text" || strings.Contains(p.Input[0].Text, "\x1b[200~") {
		t.Fatal("native bridge used terminal framing", string(rows[1].Params))
	}
	for _, fragment := range fragments {
		if !strings.Contains(p.Input[0].Text, fragment) {
			t.Fatalf("native typed input lost %q: %s", fragment, p.Input[0].Text)
		}
	}
}
func TestServerNativeBrowserAskAttachedTypedTurn(t *testing.T) {
	f, token, ws, row, audit := serverBridgeFixture(t, true)
	body := `{"session_id":"` + row.ID + `","url":"https://example.invalid/path","text":"  explain the selected source  "}`
	w := call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/browser/ask", body, token, nil)
	status(t, w, 200)
	assertServerBridgeTurn(t, audit, "[Browser context]", "https://example.invalid/path", "Question from user:\nexplain the selected source")
	// Busy current control must reject another explicit send, preserving its draft.
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/browser/ask", body, token, nil), 409)
	if len(serverBridgeRequests(t, audit)) != 2 {
		t.Fatal("browser send replayed an active turn")
	}
}
func TestServerNativeContextPacketsPreserveRedactionAndTypedDelivery(t *testing.T) {
	for _, kind := range []string{"api", "db", "broker"} {
		t.Run(kind, func(t *testing.T) {
			f, token, ws, row, audit := serverBridgeFixture(t, true)
			body := `{"kind":"` + kind + `","payload":{"password":"synthetic-never-deliver","answer":42}}`
			path := "/api/v1/workspaces/" + ws + "/agents/" + row.ID + "/context-packet/"
			preview := call(t, f.app.handler, "POST", path+"preview", body, token, nil)
			status(t, preview, 200)
			if strings.Contains(preview.Body.String(), "synthetic-never-deliver") {
				t.Fatal("preview leaked original source secret")
			}
			if len(serverBridgeRequests(t, audit)) != 1 {
				t.Fatal("preview submitted native provider work")
			}
			response := call(t, f.app.handler, "POST", path+"send", body, token, nil)
			status(t, response, 200)
			f.app.agentPackets.jobs.Wait() // Join the actual accepted owner-lifetime delay/job.
			assertServerBridgeTurn(t, audit, "42", "[redacted]")
			raw, _ := json.Marshal(serverBridgeRequests(t, audit))
			if strings.Contains(string(raw), "synthetic-never-deliver") {
				t.Fatal("context bridge delivered unredacted input")
			}
		})
	}
}
func TestServerNativeBrowserAndPacketNeverImplicitlyAttach(t *testing.T) {
	f, token, ws, row, audit := serverBridgeFixture(t, false)
	body := `{"session_id":"` + row.ID + `","url":"https://example.invalid/path","text":"remain a draft"}`
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/browser/ask", body, token, nil), 409)
	if len(serverBridgeRequests(t, audit)) != 0 {
		t.Fatal("browser Ask implicitly attached/resumed")
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/agents/"+row.ID+"/context-packet/send", `{"kind":"api","payload":null}`, token, nil), 200)
	f.app.agentPackets.jobs.Wait()
	if len(serverBridgeRequests(t, audit)) != 0 {
		t.Fatal("queued packet implicitly attached/resumed")
	}
}

func TestServerNativeBrowserAnnotationSendAttachedTypedTurn(t *testing.T) {
	f, token, ws, row, audit := serverBridgeFixture(t, true)
	marks, e := browser.NewAnnotationsRepo(f.store)
	if e != nil {
		t.Fatal(e)
	}
	mark, e := marks.Create(context.Background(), browser.NewAnnotation{WorkspaceID: ws, URL: "https://example.invalid/marked", Selector: "#chosen", Excerpt: "kept excerpt", Comment: "user note", Color: "yellow"})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/browser/annotations/" + mark.ID + "/send"
	status(t, call(t, f.app.handler, "POST", path, `{"session_id":"`+row.ID+`"}`, token, nil), 200)
	assertServerBridgeTurn(t, audit, "[Browser mark]", "#chosen", "kept excerpt", "user note")
}
func TestServerNativeMCPSendMessageRetainsGovernedDelivery(t *testing.T) {
	f, token, _, row, audit := serverBridgeFixture(t, true)
	ctx := context.Background()
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.app.grants.SetGrants(ctx, actor.EffectiveUser.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}, {Feature: access.Mcp, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	put := func(key, value string) {
		t.Helper()
		if e := settings.New(f.store).Put(ctx, key, []byte(value)); e != nil {
			t.Fatal(e)
		}
	}
	assertEnabled := func(want bool) {
		t.Helper()
		light := call(t, f.app.handler, "GET", "/api/v1/mcp/otto-server/enabled", "", token, nil)
		status(t, light, 200)
		var projected struct {
			Enabled []string `json:"enabled"`
		}
		if err := json.Unmarshal(light.Body.Bytes(), &projected); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, name := range projected.Enabled {
			if name == "otto.send_message" {
				found = true
			}
		}
		if found != want {
			t.Fatal("actual effective enabled projection disagrees with bare-key fixture", want, light.Body.String())
		}
		catalog := call(t, f.app.handler, "GET", "/api/v1/mcp/otto-server", "", token, nil)
		status(t, catalog, 200)
		var full struct {
			Tools []struct {
				Name    string `json:"name"`
				Enabled bool   `json:"enabled"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(catalog.Body.Bytes(), &full); err != nil {
			t.Fatal(err)
		}
		seen := false
		for _, tool := range full.Tools {
			if tool.Name == "otto.send_message" {
				seen = true
				if tool.Enabled != want {
					t.Fatal("actual control-plane catalog differs from effective grant", catalog.Body.String())
				}
			}
		}
		if !seen {
			t.Fatal("canonical message tool missing from actual catalog")
		}
	}
	put("mcp_otto_server_enabled", "true")
	put("mcp_require_approval_dangerous", "false")
	put("mcp_otto_server_tools", `[]`)
	assertEnabled(false)
	body := `{"tool":"otto.send_message","arguments":{"session_id":"` + row.ID + `","text":"shared native prompt"}}`
	denied := call(t, f.app.handler, "POST", "/api/v1/mcp/otto-tools/invoke", body, token, nil)
	status(t, denied, 200)
	if !strings.Contains(denied.Body.String(), `"executed":false`) || len(serverBridgeRequests(t, audit)) != 1 {
		t.Fatal("disabled governed native message caused provider work", denied.Body.String())
	}
	put("mcp_otto_server_tools", `["send_message"]`)
	assertEnabled(true)
	allowed := call(t, f.app.handler, "POST", "/api/v1/mcp/otto-tools/invoke", body, token, nil)
	status(t, allowed, 200)
	if !strings.Contains(allowed.Body.String(), `"executed":true`) {
		t.Fatal("actual approved/enabled MCP self-call did not reach native message bridge", allowed.Body.String())
	}
	assertServerBridgeTurn(t, audit, "shared native prompt")
	var count int
	if e := f.store.Reader.QueryRow(`SELECT count(*) FROM mcp_call_log WHERE tool='otto.send_message'`).Scan(&count); e != nil || count != 2 {
		t.Fatal("governed message lost actual two-call audit", count, e)
	}
}
