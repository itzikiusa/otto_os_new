package apiclient

import (
	"context"
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamWebSocketActualPrivateEchoAndSourceRestrictions(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer synthetic" || q.URL.RawQuery != "q=value" {
			t.Error(q.Header, q.URL)
		}
		c, err := (&ws.Upgrader{}).Upgrade(w, q, nil)
		if err != nil {
			return
		}
		defer c.Close()
		kind, data, err := c.ReadMessage()
		if err == nil {
			c.WriteMessage(kind, data)
		}
	}))
	defer s.Close()
	in := ExecuteRequest{URL: "ws" + strings.TrimPrefix(s.URL, "http"), Method: "GET", Auth: map[string]any{"type": "bearer", "token": "synthetic"}, Query: []any{map[string]any{"key": "q", "value": "value"}}}
	p, err := e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, in)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := p.OpenWebSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.WriteMessage(ws.TextMessage, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.ReadMessage()
	if err != nil || string(b) != "hello" {
		t.Fatal(string(b), err)
	}
	no := false
	id := "x"
	for _, bad := range []ExecuteRequest{{Method: "POST"}, {Method: "GET", Body: "x"}, {Method: "GET", VerifySSL: &no}, {Method: "GET", SSHConnectionID: &id}} {
		if _, err = e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, bad); err == nil || !strings.Contains(err.Error(), "WebSocket supports GET headers") {
			t.Fatal(err)
		}
	}
}

func TestStreamWebSocketSourceReservedHeadersReachActualPeer(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	key := "dGhlIHNhbXBsZSBub25jZQ=="
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Host != "source-host.invalid" || q.Header.Get("Connection") != "keep-alive, Upgrade" || q.Header.Get("Upgrade") != "WEBSOCKET" || q.Header.Get("Sec-WebSocket-Key") != key || q.Header.Get("Sec-WebSocket-Extensions") != "source-ignored-extension" {
			t.Error("source headers changed", q.Host, q.Header)
		}
		c, err := (&ws.Upgrader{Subprotocols: []string{"chat"}}).Upgrade(w, q, nil)
		if err != nil {
			return
		}
		defer c.Close()
		kind, b, err := c.ReadMessage()
		if err == nil {
			c.WriteMessage(kind, b)
		}
	}))
	defer s.Close()
	rows := []any{}
	for k, v := range map[string]string{"Host": "source-host.invalid", "Connection": "keep-alive, Upgrade", "Upgrade": "WEBSOCKET", "Sec-WebSocket-Key": key, "Sec-WebSocket-Version": "13", "Sec-WebSocket-Extensions": "source-ignored-extension", "Sec-WebSocket-Protocol": "chat"} {
		rows = append(rows, map[string]any{"key": k, "value": v})
	}
	p, err := e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, ExecuteRequest{URL: "ws" + strings.TrimPrefix(s.URL, "http"), Method: "GET", Headers: rows})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	c, err := p.OpenWebSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Subprotocol() != "chat" {
		t.Fatal(c.Subprotocol())
	}
	if err = c.WriteMessage(ws.TextMessage, []byte("survived")); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.ReadMessage()
	if err != nil || string(b) != "survived" {
		t.Fatal(string(b), err)
	}
}
