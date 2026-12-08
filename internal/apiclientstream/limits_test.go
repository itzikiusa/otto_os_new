package apiclientstream

import (
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStreamSourceSSEOneMiBPendingBound(t *testing.T) {
	h, _, _ := streamFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		w.Write([]byte(strings.Repeat("a", (1<<20)+1)))
		w.(http.Flusher).Flush()
	}))
	defer up.Close()
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": up.URL}})
	var msg map[string]any
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "open" {
		t.Fatal(msg, err)
	}
	if err := c.ReadJSON(&msg); err != nil || msg["type"] != "error" || msg["message"] != "SSE event exceeds 1 MiB" {
		t.Fatal(msg, err)
	}
}
func TestStreamSourceWebSocketOneMiBMessageAndFrameBounds(t *testing.T) {
	for _, fragmented := range []bool{false, true} {
		t.Run(map[bool]string{false: "single-frame", true: "fragmented"}[fragmented], func(t *testing.T) {
			h, _, _ := streamFixture(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				size := 1 << 21
				if fragmented {
					size = 512
				}
				c, err := (&ws.Upgrader{WriteBufferSize: size}).Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer c.Close()
				c.WriteMessage(ws.BinaryMessage, []byte(strings.Repeat("a", (1<<20)+1)))
				c.SetReadDeadline(time.Now().Add(time.Second))
				c.ReadMessage()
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
			if err := c.ReadJSON(&msg); err != nil || msg["type"] != "error" {
				t.Fatal("oversized source message delivered", msg, err)
			}
		})
	}
}
func TestStreamSourceUnknownStatusDisplay(t *testing.T) {
	h, _, _ := streamFixture(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(777) }))
	defer up.Close()
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": up.URL}})
	var msg map[string]any
	if err := c.ReadJSON(&msg); err != nil || msg["detail"] != "777 <unknown status code> — streaming events" {
		t.Fatal(msg, err)
	}
}
