package browser

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func cdpPeer(t *testing.T, respond func(*websocket.Conn, map[string]any) bool) string {
	t.Helper()
	var mu sync.Mutex
	clients := map[*websocket.Conn]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if e != nil {
			return
		}
		mu.Lock()
		clients[conn] = true
		mu.Unlock()
		defer func() { conn.Close(); mu.Lock(); delete(clients, conn); mu.Unlock() }()
		for {
			var msg map[string]any
			if conn.ReadJSON(&msg) != nil {
				return
			}
			if !respond(conn, msg) {
				return
			}
		}
	}))
	t.Cleanup(func() {
		mu.Lock()
		for c := range clients {
			c.Close()
		}
		mu.Unlock()
		srv.Close()
	})
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}
func TestCDPClientCorrelatesCallsEventsAndExactValues(t *testing.T) {
	addr := cdpPeer(t, func(c *websocket.Conn, m map[string]any) bool {
		id := m["id"]
		method := m["method"].(string)
		if method == "event" {
			c.WriteJSON(map[string]any{"method": "Page.loadEventFired", "params": map[string]any{"timestamp": 1}})
		}
		c.WriteJSON(map[string]any{"id": id, "result": map[string]any{"method": method, "large": json.Number("18446744073709551615")}})
		return true
	})
	c, e := DialCDP(context.Background(), addr)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.callBudget = time.Second
	var wg sync.WaitGroup
	for _, method := range []string{"first", "event", "last"} {
		method := method
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := c.call(context.Background(), method, map[string]any{}, "session")
			if e != nil || cdpString(cdpField(v, "method")) != method || string(cdpField(v, "large").(json.Number)) != "18446744073709551615" {
				t.Error(v, e)
			}
		}()
	}
	wg.Wait()
	event, e := c.nextEvent(context.Background())
	if e != nil || event.method != "Page.loadEventFired" {
		t.Fatal(event, e)
	}
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()
	if n != 0 {
		t.Fatal("pending calls leaked", n)
	}
}
func TestCDPCallCancellationRemovesPendingWithoutClosingOthers(t *testing.T) {
	entered := make(chan struct{})
	addr := cdpPeer(t, func(c *websocket.Conn, m map[string]any) bool {
		if m["method"] == "hang" {
			close(entered)
			return true
		}
		c.WriteJSON(map[string]any{"id": m["id"], "result": map[string]any{"ok": true}})
		return true
	})
	c, e := DialCDP(context.Background(), addr)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.callBudget = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := c.call(ctx, "hang", map[string]any{}, ""); done <- e }()
	<-entered
	cancel()
	if e = <-done; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()
	if n != 0 {
		t.Fatal("cancelled pending leaked", n)
	}
	if _, e = c.call(context.Background(), "live", map[string]any{}, ""); e != nil {
		t.Fatal("cancel killed connection", e)
	}
}
func TestCDPProtocolErrorsAndCloseJoin(t *testing.T) {
	addr := cdpPeer(t, func(c *websocket.Conn, m map[string]any) bool {
		c.WriteMessage(websocket.BinaryMessage, []byte("ignored"))
		c.WriteMessage(websocket.TextMessage, []byte("invalid JSON"))
		c.WriteJSON(map[string]any{"id": m["id"], "error": map[string]any{"code": -32601, "message": "missing <Fetch>"}})
		return true
	})
	c, e := DialCDP(context.Background(), addr)
	if e != nil {
		t.Fatal(e)
	}
	_, e = c.call(context.Background(), "Fetch.enable", map[string]any{}, "")
	var ce *CDPError
	if !errors.As(e, &ce) || ce.Kind != CDPProtocol || !strings.Contains(ce.Message, "missing <Fetch>") {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() { c.Close(); c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close did not join tasks")
	}
}
