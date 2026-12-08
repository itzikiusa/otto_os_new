package websocket

import (
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSharedGameProtocolUsesExistingSourceHandshake(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !CheckUpgrade(w, r) {
			return
		}
		conn, e := UpgradeProtocol(w, r, nil, 20480, "otto-game")
		if e != nil {
			return
		}
		defer conn.Close()
		_ = conn.WriteMessage(ws.TextMessage, []byte(`{"type":"pong"}`))
	}))
	defer server.Close()
	d := ws.Dialer{Subprotocols: []string{"otto-game", "capability"}}
	c, response, e := d.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if c.Subprotocol() != "otto-game" || response.Header.Get("Sec-WebSocket-Protocol") != "otto-game" {
		t.Fatal("protocol echo")
	}
	_, raw, e := c.ReadMessage()
	if e != nil || string(raw) != `{"type":"pong"}` {
		t.Fatal("actual peer", e)
	}
}
func TestSharedGameUpgradeExtractorRunsBeforeCapabilityHandler(t *testing.T) {
	r := httptest.NewRequest("GET", "/ws/game-rooms/id?token=bad", nil)
	w := httptest.NewRecorder()
	if CheckUpgrade(w, r) || w.Code != 400 || w.Body.String() != "Connection header did not include 'upgrade'" {
		t.Fatal(w.Code, w.Body.String())
	}
}
