package apiclientstream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
)

func TestStreamAgentEchoScrubsResolvedSecretInSSEAndWebSocket(t *testing.T) {
	const secretVal = "synthetic-agent-stream-secret-4242"

	ctx := context.Background()
	s, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	rootUser, err := identity.New(s).Create(ctx, "root", "hash", "Root", true)
	if err != nil {
		t.Fatal(err)
	}
	wsRepo := workspaces.New(s)
	wsRec, err := wsRepo.Create(ctx, "W", t.TempDir(), rootUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wsRepo.PatchSettings(ctx, wsRec.ID, map[string]any{"api_client": map[string]any{"allow_local": true}}); err != nil {
		t.Fatal(err)
	}
	agentSess, err := sessionsrepo.New(s).Create(ctx, sessionsrepo.NewSession{
		WorkspaceID: wsRec.ID,
		Kind:        sessionmodel.Agent,
		Provider:    "claude",
		Title:       "Agent",
		CWD:         wsRec.RootPath,
		CreatedBy:   rootUser.ID,
		Meta:        json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(64)
	if err != nil {
		t.Fatal(err)
	}
	vault := secrets.NewFileStore(t.TempDir())
	repo := apiclient.NewRepository(s)
	exec, err := apiclient.NewExecutor(repo, vault, bus)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Close() })

	ssePeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Secret-Key")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: echo-" + got + "\nid: " + got + "\ndata: token=" + got + "\n\n"))
	}))
	defer ssePeer.Close()

	wsPeer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("X-Secret-Key")
		up, upErr := (&ws.Upgrader{}).Upgrade(w, r, nil)
		if upErr != nil {
			return
		}
		defer up.Close()
		_ = up.WriteMessage(ws.TextMessage, []byte("text:"+got))
		_ = up.WriteMessage(ws.BinaryMessage, []byte("bin:"+got))
		up.SetReadDeadline(time.Now().Add(time.Second))
		_, _, _ = up.ReadMessage()
	}))
	defer wsPeer.Close()

	savedSSE, err := repo.SaveSecureRequest(ctx, wsRec.ID, "", apiclient.UpsertRequest{
		Name:   "Saved Agent SSE",
		Method: "GET",
		URL:    ssePeer.URL,
		Auth:   map[string]any{"type": "api_key", "in": "header", "key": "X-Secret-Key", "value": secretVal},
	}, vault)
	if err != nil {
		t.Fatal(err)
	}
	savedWS, err := repo.SaveSecureRequest(ctx, wsRec.ID, "", apiclient.UpsertRequest{
		Name:   "Saved Agent WS",
		Method: "GET",
		URL:    "ws" + strings.TrimPrefix(wsPeer.URL, "http"),
		Auth:   map[string]any{"type": "api_key", "in": "header", "key": "X-Secret-Key", "value": secretVal},
	}, vault)
	if err != nil {
		t.Fatal(err)
	}

	sid := agentSess.ID
	h, err := New(Options{
		Store:         s,
		Executor:      exec,
		Authenticator: fixtureAuth{auth.Context{EffectiveUser: rootUser, RealUser: rootUser, ManagedSessionID: &sid}},
		Roles:         access.NewRoleChecker(s),
		Grants:        access.NewGrantsRepo(s),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	srv := httptest.NewServer(h)
	defer srv.Close()

	dialStream := func() *ws.Conn {
		t.Helper()
		c, _, err := (&ws.Dialer{Subprotocols: []string{"otto-bearer", "owned"}}).Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/api-client/stream?workspace_id="+wsRec.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// 1. SSE echo must scrub secret from event, data, and id for agent actors.
	c1 := dialStream()
	defer c1.Close()
	if err := c1.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": savedSSE.URL, "auth": savedSSE.Auth}}); err != nil {
		t.Fatal(err)
	}
	var openMsg, evMsg map[string]any
	if err := c1.ReadJSON(&openMsg); err != nil || openMsg["type"] != "open" {
		t.Fatal(openMsg, err)
	}
	if err := c1.ReadJSON(&evMsg); err != nil || evMsg["type"] != "event" {
		t.Fatal(evMsg, err)
	}
	if strings.Contains(evMsg["data"].(string), secretVal) || strings.Contains(evMsg["event"].(string), secretVal) || strings.Contains(evMsg["id"].(string), secretVal) {
		t.Fatalf("agent SSE event leaked secret: %#v", evMsg)
	}
	if evMsg["data"] != "token=***" {
		t.Fatalf("expected scrubbed SSE data token=***, got %#v", evMsg["data"])
	}

	// 2. WebSocket echo must scrub secret from both text and binary inbound frames for agent actors.
	c2 := dialStream()
	defer c2.Close()
	if err := c2.WriteJSON(map[string]any{"action": "open", "kind": "websocket", "request": map[string]any{"method": "GET", "url": savedWS.URL, "auth": savedWS.Auth}}); err != nil {
		t.Fatal(err)
	}
	if err := c2.ReadJSON(&openMsg); err != nil || openMsg["type"] != "open" {
		t.Fatal(openMsg, err)
	}
	var textMsg, binMsg map[string]any
	if err := c2.ReadJSON(&textMsg); err != nil || textMsg["type"] != "message" || textMsg["binary"] != false {
		t.Fatal(textMsg, err)
	}
	if strings.Contains(textMsg["data"].(string), secretVal) || textMsg["data"] != "text:***" {
		t.Fatalf("agent WS text message leaked secret: %#v", textMsg)
	}
	if err := c2.ReadJSON(&binMsg); err != nil || binMsg["type"] != "message" || binMsg["binary"] != true {
		t.Fatal(binMsg, err)
	}
	decoded, err := base64.StdEncoding.DecodeString(binMsg["data"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(decoded), secretVal) || string(decoded) != "bin:***" {
		t.Fatalf("agent WS binary message leaked secret: %q", string(decoded))
	}
}
