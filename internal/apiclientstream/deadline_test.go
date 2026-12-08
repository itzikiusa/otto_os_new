package apiclientstream

import (
	"context"
	ws "github.com/gorilla/websocket"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"otto/internal/apiclient"
	"otto/internal/netguard"
	"strings"
	"testing"
	"time"
)

type blockedResolver struct{ entered chan struct{} }

func (b blockedResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if b.entered != nil {
		select {
		case b.entered <- struct{}{}:
		default:
		}
	}
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestStreamWebSocketTimeoutIncludesSourcePreparation(t *testing.T) {
	h, e, s := streamFixture(t)
	_, err := s.Writer.Exec(`UPDATE workspaces SET settings_json='{}' WHERE id='w'`)
	if err != nil {
		t.Fatal(err)
	}
	next, err := apiclient.NewExecutorWithOptions(apiclient.NewRepository(s), fixtureSecrets{}, e.EventBus(), apiclient.ExecutorOptions{Guard: &netguard.Guard{Resolver: blockedResolver{}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { next.Close() })
	h.o.Executor = next
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "websocket", "request": map[string]any{"method": "GET", "url": "wss://owned.invalid", "timeout_ms": 20}})
	var msg map[string]any
	if err = c.ReadJSON(&msg); err != nil || msg["type"] != "error" || msg["message"] != "WebSocket connection timed out" {
		t.Fatal(msg, err)
	}
}

func TestStreamSourceControlFrameCancelsConnecting(t *testing.T) {
	h, e, s := streamFixture(t)
	s.Writer.Exec(`UPDATE workspaces SET settings_json='{}' WHERE id='w'`)
	entered := make(chan struct{}, 1)
	next, err := apiclient.NewExecutorWithOptions(apiclient.NewRepository(s), fixtureSecrets{}, e.EventBus(), apiclient.ExecutorOptions{Guard: &netguard.Guard{Resolver: blockedResolver{entered: entered}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { next.Close() })
	h.o.Executor = next
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "sse", "request": map[string]any{"method": "GET", "url": "https://owned.invalid"}})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("not preparing")
	}
	if err = c.WriteControl(ws.PingMessage, []byte("owned"), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(until) {
		h.mu.Lock()
		n := len(h.leases)
		h.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("source any-frame connecting cancellation did not retire owned handler")
}

func TestStreamCloseCancelsActualPendingWebSocketHandshake(t *testing.T) {
	h, _, _ := streamFixture(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release }))
	defer up.Close()
	defer close(release)
	server := httptest.NewServer(h)
	defer server.Close()
	c := connectStream(t, server)
	defer c.Close()
	c.WriteJSON(map[string]any{"action": "open", "kind": "ws", "request": map[string]any{"method": "GET", "url": "ws" + strings.TrimPrefix(up.URL, "http")}})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("no handshake")
	}
	done := make(chan struct{})
	go func() { h.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("Close did not cancel/join pending upstream handshake")
	}
}
