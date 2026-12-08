package gamehttp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	ws "github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"otto/internal/agentpolicy"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/hostguard"
	"otto/internal/identity"
	"otto/internal/rooms/games"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) (*Server, *httptest.Server, string, *auth.Repo) {
	t.Helper()
	store, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = store.Close() })
	user, e := identity.New(store).Create(context.Background(), "owner", "unused", "Host", true)
	if e != nil {
		t.Fatal(e)
	}
	repo := auth.New(store)
	token, e := repo.Issue(context.Background(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	guard := hostguard.New(hostguard.Options{LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "", nil }})
	bus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	policy, e := agentpolicy.New(agentpolicy.Options{Store: store, Events: bus, BootID: "private-game-fixture"})
	if e != nil {
		t.Fatal(e)
	}
	requestGuard := func(r *http.Request, a auth.Context) error {
		if agentpolicy.ReadOnlyRouteAllowed(r.Method, r.URL.Path) {
			return nil
		}
		sid := a.ManagedSessionID
		if sid == nil {
			sid = a.MCPSessionID
		}
		if sid == nil {
			return nil
		}
		readOnly := policy.SessionReadOnly(r.Context(), *sid)
		if readOnly == nil || *readOnly {
			return core.Error{Kind: core.Forbidden, Detail: "this agent session is read-only: it may read but not change anything"}
		}
		return nil
	}
	h, e := New(Options{Store: store, Auth: repo, Registry: games.NewRegistry(), HostGuard: guard, BaseURL: "http://127.0.0.1:7700", RequestGuard: requestGuard})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := h.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return h, server, token, repo
}
func request(t *testing.T, server *httptest.Server, method, path, token, body string, status int) []byte {
	t.Helper()
	r, e := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	res, e := server.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	raw, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	if res.StatusCode != status {
		t.Fatalf("status %d want %d (private response: %d bytes)", res.StatusCode, status, len(raw))
	}
	if status == 200 && strings.HasPrefix(path, "/api/v1/game-") && res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("credential caching")
	}
	return raw
}
func credential(t *testing.T, raw []byte) games.Credential {
	t.Helper()
	var c games.Credential
	if e := json.Unmarshal(raw, &c); e != nil {
		t.Fatal(e)
	}
	return c
}
func connect(t *testing.T, s *httptest.Server, id, token string) *ws.Conn {
	t.Helper()
	d := ws.Dialer{Subprotocols: []string{"otto-game", token}}
	c, _, e := d.Dial("ws"+strings.TrimPrefix(s.URL, "http")+"/ws/game-rooms/"+id, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.Close() })
	if c.Subprotocol() != "otto-game" {
		t.Fatal("protocol")
	}
	return c
}
func event(t *testing.T, c *ws.Conn, kind string) map[string]any {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		typ, raw, e := c.ReadMessage()
		if e != nil {
			t.Fatal(e)
		}
		if typ != ws.TextMessage {
			continue
		}
		var v map[string]any
		if e = json.Unmarshal(raw, &v); e != nil {
			t.Fatal(e)
		}
		if v["type"] == kind {
			return v
		}
	}
}
func send(t *testing.T, c *ws.Conn, raw string) {
	t.Helper()
	if e := c.WriteMessage(ws.TextMessage, []byte(raw)); e != nil {
		t.Fatal(e)
	}
}
func TestPublicJoinAndSocketNeverGrantOwnerAuthority(t *testing.T) {
	_, s, owner, repo := setup(t)
	body := `{"name":"Host","config":{"game":"shooter","map":"isle"}}`
	request(t, s, "POST", "/api/v1/game-rooms", "", body, 401)
	a, e := repo.Authenticate(context.Background(), owner)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := repo.IssueMCPToken(context.Background(), a.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", mcp, body, 403)
	host := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, body, 200))
	hc := connect(t, s, host.RoomID, host.Token)
	event(t, hc, "state")
	raw, _ := json.Marshal(map[string]string{"room_id": host.RoomID, "invite": *host.Invite, "name": "Guest"})
	guest := credential(t, request(t, s, "POST", "/api/v1/game-room-join", "", string(raw), 200))
	badInvite, _ := json.Marshal(map[string]string{"room_id": host.RoomID, "invite": strings.Repeat("x", 43), "name": "Guest"})
	request(t, s, "POST", "/api/v1/game-room-join", "", string(badInvite), 401)
	if guest.Invite != nil || guest.InviteURL != nil {
		t.Fatal("guest invite leak")
	}
	request(t, s, "POST", "/api/v1/game-rooms", guest.Token, body, 401)
	for _, bad := range []string{owner, *host.Invite} {
		d := ws.Dialer{Subprotocols: []string{"otto-game", bad}}
		c, _, e := d.Dial("ws"+strings.TrimPrefix(s.URL, "http")+"/ws/game-rooms/"+host.RoomID, nil)
		if c != nil {
			c.Close()
		}
		if e == nil {
			t.Fatal("owner/invite entered socket")
		}
	}
	gc := connect(t, s, host.RoomID, guest.Token)
	st := event(t, gc, "state")
	generation := uint64(st["room"].(map[string]any)["generation"].(float64))
	send(t, hc, `{"type":"ready","ready":true}`)
	send(t, gc, `{"type":"ready","ready":true}`)
	for {
		v := event(t, hc, "state")["room"].(map[string]any)
		ready := true
		for _, m := range v["members"].([]any) {
			ready = ready && m.(map[string]any)["ready"].(bool)
		}
		if ready {
			break
		}
	}
	start, _ := json.Marshal(map[string]any{"type": "start", "round": 1, "generation": generation})
	send(t, gc, string(start))
	if !strings.Contains(event(t, gc, "error")["message"].(string), "host") {
		t.Fatal("host permission")
	}
	send(t, hc, string(start))
	for {
		if event(t, gc, "state")["room"].(map[string]any)["phase"] == "playing" {
			break
		}
	}
	input, _ := json.Marshal(map[string]any{"type": "input", "round": 1, "generation": generation, "seq": 1, "data": map[string]int{"forward": 1}})
	send(t, gc, string(input))
	relayed := event(t, hc, "input")
	if relayed["slot"] != float64(1) || relayed["data"].(map[string]any)["forward"] != float64(1) {
		t.Fatal("input")
	}
	snapshot, _ := json.Marshal(map[string]any{"type": "snapshot", "round": 1, "generation": generation, "seq": 1, "data": map[string]int{"tick": 99}})
	send(t, hc, string(snapshot))
	if event(t, gc, "snapshot")["data"].(map[string]any)["tick"] != float64(99) {
		t.Fatal("snapshot")
	}
	finish, _ := json.Marshal(map[string]any{"type": "finish", "round": 1, "generation": generation, "result": map[string]int{"winner": 0}})
	send(t, hc, string(finish))
	if event(t, gc, "finished")["result"].(map[string]any)["winner"] != float64(0) {
		t.Fatal("finished result")
	}
	send(t, gc, `{"type":"rematch"}`)
	send(t, hc, `{"type":"rematch"}`)
	for {
		v := event(t, hc, "state")["room"].(map[string]any)
		if v["round"] == float64(2) {
			if v["phase"] != "lobby" {
				t.Fatal("round")
			}
			break
		}
	}
	send(t, gc, `{"type":"leave"}`)
	event(t, gc, "closed")
	for {
		state := event(t, hc, "state")["room"].(map[string]any)
		if state["members"].([]any)[1].(map[string]any)["left"] == true {
			break
		}
	}
	send(t, hc, `{"type":"leave"}`)
	event(t, hc, "closed")
}

func TestHTTPSourceExtractorsBodyLimitAndViewGrant(t *testing.T) {
	h, s, owner, repo := setup(t)
	body := `{"name":"Host","config":{"game":"shooter","map":"isle"}}`
	request(t, s, "POST", "/api/v1/game-rooms", "", "{", 401)
	for _, raw := range []string{`{"Name":"Host","config":{"game":"kart","map":"meadow"}}`, `{"name":"Host","config":{"game":"shooter","map":"isle","extra":1}}`, `{"name":"Host","name":"again","config":{"game":"shooter","map":"isle"}}`} {
		request(t, s, "POST", "/api/v1/game-rooms", owner, raw, 422)
	}
	request(t, s, "POST", "/api/v1/game-rooms", owner, "{", 400)
	request(t, s, "GET", "/api/v1/game-rooms", owner, "", 405)
	r, _ := http.NewRequest("POST", s.URL+"/api/v1/game-rooms", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+owner)
	res, e := s.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if res.StatusCode != 415 {
		t.Fatal("media", res.StatusCode)
	}
	padded := body + strings.Repeat(" ", bodyLimit-len(body))
	request(t, s, "POST", "/api/v1/game-rooms", owner, padded+" ", 413)
	request(t, s, "POST", "/api/v1/game-rooms", owner, padded, 200)
	request(t, s, "POST", "/api/v1/game-rooms", owner, `["Positional",["kart","meadow"]]`, 200)
	user, e := identity.New(h.o.Store).Create(context.Background(), "view", "unused", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	token, e := repo.Issue(context.Background(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", token, body, 403)
	_, e = h.o.Store.Writer.ExecContext(context.Background(), `INSERT INTO user_feature_grants(user_id,feature,capability) VALUES(?, 'agents', 'view')`, user.ID)
	if e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", token, body, 200)
	impersonated, e := repo.IssueImpersonationToken(context.Background(), user.ID, user.ID, time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", impersonated, body, 200)
	impersonated, e = repo.IssueImpersonationToken(context.Background(), user.ID, (func() string {
		a, e := repo.Authenticate(context.Background(), owner)
		if e != nil {
			t.Fatal(e)
		}
		return a.EffectiveUser.ID
	})(), time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", impersonated, body, 403)
}
func TestConfiguredOriginAndHostGuardUseActualSettings(t *testing.T) {
	h, s, owner, _ := setup(t)
	body := `{"name":"Host","config":{"game":"shooter","map":"isle"}}`
	if e := h.settings.Put(context.Background(), "room_public_origin", json.RawMessage(`"https://games.example/"`)); e != nil {
		t.Fatal(e)
	}
	c := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, body, 200))
	if c.InviteURL == nil || *c.InviteURL != "https://games.example/#/game-room/"+c.RoomID+"?invite="+*c.Invite {
		t.Fatal("configured invite URL")
	}
	if e := h.settings.Put(context.Background(), "room_public_origin", json.RawMessage(`"http://example.com/path"`)); e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", owner, body, 400)
	if e := h.settings.Put(context.Background(), "room_public_origin", json.RawMessage(`42`)); e != nil {
		t.Fatal(e)
	}
	request(t, s, "POST", "/api/v1/game-rooms", owner, body, 200)
	r, _ := http.NewRequest("POST", s.URL+"/api/v1/game-room-join", strings.NewReader(`{}`))
	r.Host = "unowned.invalid"
	r.Header.Set("Content-Type", "application/json")
	res, e := s.Client().Do(r)
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	if res.StatusCode != 421 {
		t.Fatal("mandatory host guard", res.StatusCode)
	}
}
func TestUpgradeExtractorQueriesDuplicateHeadersAndDuplicateConnection(t *testing.T) {
	_, s, owner, _ := setup(t)
	h := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
	response, e := s.Client().Get(s.URL + "/ws/game-rooms/" + h.RoomID + "?token=bad")
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != 400 || string(raw) != "Connection header did not include 'upgrade'" {
		t.Fatal("extractor order", response.StatusCode, string(raw))
	}
	base := "ws" + strings.TrimPrefix(s.URL, "http") + "/ws/game-rooms/" + h.RoomID
	for _, suffix := range []string{"?", "?token=bad"} {
		d := ws.Dialer{Subprotocols: []string{"otto-game", h.Token}}
		c, response, e := d.Dial(base+suffix, nil)
		if c != nil {
			c.Close()
		}
		if e == nil || response == nil || response.StatusCode != 401 {
			t.Fatal("query auth")
		}
		response.Body.Close()
	}
	headers := http.Header{"Sec-Websocket-Protocol": {"otto-game, " + h.Token, "extra"}}
	_, response, e = (&ws.Dialer{}).Dial(base, headers)
	if e == nil || response == nil || response.StatusCode != 401 {
		t.Fatal("duplicate protocol")
	}
	response.Body.Close()
	first := connect(t, s, h.RoomID, h.Token)
	event(t, first, "state")
	second := connect(t, s, h.RoomID, h.Token)
	if !strings.Contains(event(t, second, "error")["message"].(string), "already connected") {
		t.Fatal("duplicate member")
	}
	send(t, first, `{"type":"ping"}`)
	event(t, first, "pong")
}
func TestSocketFatalMalformedBinaryAndRateTraffic(t *testing.T) {
	for _, mode := range []string{"malformed", "binary", "rate", "message-limit"} {
		t.Run(mode, func(t *testing.T) {
			_, s, owner, _ := setup(t)
			h := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
			c := connect(t, s, h.RoomID, h.Token)
			event(t, c, "state")
			switch mode {
			case "malformed":
				send(t, c, `{"type":"ready","ready":null}`)
				if event(t, c, "error")["message"] != "invalid: Invalid game command" {
					t.Fatal("generic command error")
				}
			case "binary":
				if e := c.WriteMessage(ws.BinaryMessage, []byte{1}); e != nil {
					t.Fatal(e)
				}
			case "rate":
				for i := 0; i < 16; i++ {
					send(t, c, `{"type":"ping"}`)
				}
				if !strings.Contains(event(t, c, "error")["message"].(string), games.RateLimited) {
					t.Fatal("rate fatality")
				}
			case "message-limit":
				send(t, c, `{"type":"ping","extra":"`+strings.Repeat("a", maxMessage)+`"}`)
			}
			_ = c.SetReadDeadline(time.Now().Add(time.Second))
			for {
				_, _, e := c.ReadMessage()
				if e != nil {
					if n, ok := e.(net.Error); ok && n.Timeout() {
						t.Fatal("socket remained open")
					}
					break
				}
			}
		})
	}
}
func TestCloseJoinsActiveSocketsAndMaintainers(t *testing.T) {
	h, s, owner, _ := setup(t)
	c := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
	peer := connect(t, s, c.RoomID, c.Token)
	event(t, peer, "state")
	if h.timings.maintain != time.Second || h.timings.heartbeat != time.Second || h.timings.inbound != 15*time.Second || h.timings.send != 2*time.Second {
		t.Fatal("source defaults")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := h.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e := h.o.Registry.Get(c.RoomID); e == nil {
		t.Fatal("shutdown left room")
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, e := peer.ReadMessage(); e == nil {
		t.Fatal("shutdown left socket")
	}
	request(t, s, "POST", "/api/v1/game-room-join", "", `{}`, 409)
}

func TestCloseInterruptsAdmittedSlowHTTPBody(t *testing.T) {
	h, s, owner, _ := setup(t)
	conn, e := net.Dial("tcp", strings.TrimPrefix(s.URL, "http://"))
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	_, e = fmt.Fprintf(conn, "POST /api/v1/game-rooms HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\nExpect: 100-continue\r\n\r\n{", strings.TrimPrefix(s.URL, "http://"), owner)
	if e != nil {
		t.Fatal("private request write failed")
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	interim, e := http.ReadResponse(bufio.NewReader(conn), nil)
	if e != nil || interim.StatusCode != 100 {
		t.Fatal("private body-read admission barrier", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if e := h.Close(ctx); e != nil {
		t.Fatal("Close failed to interrupt admitted body read", e)
	}
}
func TestSocketHeartbeatTracksTextAndPongButNotPing(t *testing.T) {
	for _, kind := range []string{"ping", "pong", "text"} {
		t.Run(kind, func(t *testing.T) {
			h, s, owner, _ := setup(t)
			h.timings.heartbeat = 10 * time.Millisecond
			h.timings.inbound = 70 * time.Millisecond
			c := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
			peer := connect(t, s, c.RoomID, c.Token)
			event(t, peer, "state")
			for i := 0; i < 6; i++ {
				switch kind {
				case "ping":
					_ = peer.WriteControl(ws.PingMessage, nil, time.Now().Add(time.Second))
				case "pong":
					_ = peer.WriteControl(ws.PongMessage, nil, time.Now().Add(time.Second))
				case "text":
					send(t, peer, `{"type":"ping"}`)
					event(t, peer, "pong")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if kind == "ping" {
				_ = peer.SetReadDeadline(time.Now().Add(time.Second))
				if _, _, e := peer.ReadMessage(); e == nil {
					t.Fatal("WS Ping incorrectly refreshed heartbeat")
				}
			} else {
				send(t, peer, `{"type":"ping"}`)
				event(t, peer, "pong")
			}
		})
	}
}

func TestOwnedMaintenanceExpiresAndForgetsCreatedRoom(t *testing.T) {
	h, s, owner, _ := setup(t)
	past := time.Now().Add(-21 * time.Second)
	h.o.Registry = games.NewRegistry(games.Options{Now: func() time.Time { return past }})
	c := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
	deadline := time.Now().Add(time.Second)
	for {
		if _, e := h.o.Registry.Get(c.RoomID); e != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("owned immediate first maintenance did not expire room")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNullStoredOriginUsesActualBaseURL(t *testing.T) {
	h, s, owner, _ := setup(t)
	if e := h.settings.Put(context.Background(), "room_public_origin", json.RawMessage(`null`)); e != nil {
		t.Fatal(e)
	}
	c := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
	if c.InviteURL == nil || !strings.HasPrefix(*c.InviteURL, h.o.BaseURL+"/#/game-room/") {
		t.Fatal("source null as_str fallback")
	}
}

func TestInvalidUTF8TextClosesWithoutCommandEvent(t *testing.T) {
	_, s, owner, _ := setup(t)
	h := credential(t, request(t, s, "POST", "/api/v1/game-rooms", owner, `{"name":"Host","config":{"game":"shooter","map":"isle"}}`, 200))
	c := connect(t, s, h.RoomID, h.Token)
	event(t, c, "state")
	if e := c.WriteMessage(ws.TextMessage, []byte{0xff}); e != nil {
		t.Fatal(e)
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, e := c.ReadMessage(); e == nil {
		t.Fatal("invalid UTF8 must fail at transport, not emit a command error")
	}
}
