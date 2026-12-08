package apiclientstream

import (
	"context"
	"encoding/json"
	"errors"
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fixtureAuth struct{ value auth.Context }

func (a fixtureAuth) Authenticate(_ context.Context, s string) (auth.Context, error) {
	if s != "owned" {
		return auth.Context{}, errors.New("invalid")
	}
	return a.value, nil
}

type fixtureSecrets struct{}

func (fixtureSecrets) Get(string) (string, bool, error) { return "", false, nil }
func (fixtureSecrets) Put(string, string) error         { return nil }
func (fixtureSecrets) Delete(string) error              { return nil }
func streamFixture(t *testing.T) (*Handler, *apiclient.Executor, *state.Store) {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	_, err = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at,settings_json) VALUES('w','W','/synthetic','2026-01-01T00:00:00Z','{"api_client":{"allow_local":true}}')`)
	if err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(128)
	if err != nil {
		t.Fatal(err)
	}
	e, err := apiclient.NewExecutor(apiclient.NewRepository(s), fixtureSecrets{}, bus)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	u := identity.User{ID: "root", IsRoot: true}
	h, err := New(Options{Store: s, Executor: e, Authenticator: fixtureAuth{auth.Context{EffectiveUser: u, RealUser: u}}, Roles: access.NewRoleChecker(s), Grants: access.NewGrantsRepo(s)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h, e, s
}
func connectStream(t *testing.T, s *httptest.Server) *ws.Conn {
	t.Helper()
	d := ws.Dialer{Subprotocols: []string{"otto-bearer", "owned"}}
	c, _, err := d.Dial("ws"+strings.TrimPrefix(s.URL, "http")+"/ws/api-client/stream?workspace_id=w", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if c.Subprotocol() != "otto-bearer" {
		t.Fatal(c.Subprotocol())
	}
	return c
}
func TestStreamActualSSEBridgeAndCloseJoins(t *testing.T) {
	h, e, _ := streamFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/event-stream" {
			t.Error(r.Header)
		}
		w.WriteHeader(201)
		w.(http.Flusher).Flush()
		w.Write([]byte("event: update\nid: 42\ndata: héllo 🌍\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer up.Close()
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	if err := c.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": up.URL}}); err != nil {
		t.Fatal(err)
	}
	var msg map[string]any
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "open" || msg["detail"] != "201 Created — streaming events" {
		t.Fatal(msg, err)
	}
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "event" || msg["event"] != "update" || msg["data"] != "héllo 🌍" || msg["id"] != "42" {
		t.Fatal(msg, err)
	}
	done := make(chan struct{})
	go func() { h.Close(); e.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relay not joined")
	}
}
func TestStreamSourceOpenProtocolAndSubprotocolOnly(t *testing.T) {
	h, _, _ := streamFixture(t)
	server := httptest.NewServer(h)
	defer server.Close()
	d := ws.Dialer{}
	_, resp, err := d.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/api-client/stream?workspace_id=w&token=owned", nil)
	if err == nil || resp.StatusCode != 401 {
		t.Fatal(resp, err)
	}
	for _, q := range []map[string]any{{"action": "send", "kind": "sse", "request": map[string]any{"method": "GET", "url": "https://example.invalid"}}, {"action": "open", "kind": "other", "request": map[string]any{"method": "GET", "url": "https://example.invalid"}}} {
		c := connectStream(t, server)
		if err = c.WriteJSON(q); err != nil {
			t.Fatal(err)
		}
		var msg map[string]any
		if err = c.ReadJSON(&msg); err != nil || msg["type"] != "error" {
			t.Fatal(msg, err)
		}
		raw, _ := json.Marshal(msg)
		if q["action"] == "send" && !strings.Contains(string(raw), "first frame must be an 'open'") {
			t.Fatal(string(raw))
		}
		if q["kind"] == "other" && msg["message"] != "unknown kind: other" {
			t.Fatal(msg)
		}
		c.Close()
	}
}

func TestStreamSourceCredentialCeilingsBeforeUpgrade(t *testing.T) {
	for _, kind := range []string{"share", "mcp", "missing-managed", "viewer"} {
		t.Run(kind, func(t *testing.T) {
			h, _, s := streamFixture(t)
			a := h.o.Authenticator.(fixtureAuth).value
			switch kind {
			case "share":
				a.Scope = &auth.SessionScope{}
			case "mcp":
				a.MCPOnly = true
			case "missing-managed":
				id := "missing"
				a.ManagedSessionID = &id
			case "viewer":
				_, err := s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('viewer','viewer','x','V',0,'2026-01-01T00:00:00Z')`)
				if err != nil {
					t.Fatal(err)
				}
				_, err = s.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('w','viewer','viewer')`)
				if err != nil {
					t.Fatal(err)
				}
				a.EffectiveUser = identity.User{ID: "viewer"}
			}
			h.o.Authenticator = fixtureAuth{a}
			server := httptest.NewServer(h)
			defer server.Close()
			_, resp, err := (&ws.Dialer{Subprotocols: []string{"otto-bearer", "owned"}}).Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws/api-client/stream?workspace_id=w", nil)
			if err == nil || resp == nil || resp.StatusCode != 403 {
				t.Fatal(resp, err)
			}
		})
	}
}
func TestStreamActualWebSocketBidirectionalBinaryAndClose(t *testing.T) {
	h, _, _ := streamFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&ws.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, b, err := c.ReadMessage()
		if err == nil {
			c.WriteMessage(ws.BinaryMessage, b)
		}
		for {
			if _, _, err = c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer up.Close()
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "ws", "request": map[string]any{"method": "GET", "url": "ws" + strings.TrimPrefix(up.URL, "http")}})
	var msg map[string]any
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "open" {
		t.Fatal(msg, err)
	}
	c.WriteJSON(map[string]any{"action": "send", "data": "hello"})
	seenIn, seenOut := false, false
	for range 2 {
		if err := c.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		if msg["dir"] == "out" && msg["data"] == "hello" && msg["binary"] == false {
			seenOut = true
		}
		if msg["dir"] == "in" && msg["data"] == "aGVsbG8=" && msg["binary"] == true {
			seenIn = true
		}
	}
	if !seenIn || !seenOut {
		t.Fatal(seenIn, seenOut)
	}
	c.WriteJSON(map[string]any{"action": "close"})
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "closed" || msg["detail"] != "disconnected" {
		t.Fatal(msg, err)
	}
}

func TestStreamSourceRejectsInvalidUTF8TextFrames(t *testing.T) {
	h, _, _ := streamFixture(t)
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	if err := c.WriteMessage(ws.TextMessage, []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	var msg map[string]any
	if err := c.ReadJSON(&msg); err == nil {
		t.Fatal("invalid text was delivered to application parser", msg)
	}
}
func TestStreamSourceUpstreamInvalidTextIsErrorNotReplacement(t *testing.T) {
	h, _, _ := streamFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&ws.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.WriteMessage(ws.TextMessage, []byte{0xff})
	}))
	defer up.Close()
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "websocket", "request": map[string]any{"method": "GET", "url": "ws" + strings.TrimPrefix(up.URL, "http")}})
	var msg map[string]any
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "open" {
		t.Fatal(msg, err)
	}
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "error" || !strings.Contains(msg["message"].(string), "UTF-8") {
		t.Fatal(msg, err)
	}
}

func TestStreamSourceFrameRepresentationRetainsFieldOrderAndText(t *testing.T) {
	h, _, _ := streamFixture(t)
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "<owned>", "request": map[string]any{"method": "GET", "url": "https://owned.invalid"}})
	kind, raw, err := c.ReadMessage()
	if err != nil || kind != ws.TextMessage || string(raw) != `{"type":"error","message":"unknown kind: <owned>"}` {
		t.Fatal(string(raw), err)
	}
}
