package apiclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamWebSocketSourceRejectsMaliciousResponseHandshakes(t *testing.T) {
	for _, kind := range []string{"wrong-accept", "unexpected-protocol", "missing-protocol", "invalid-upgrade", "invalid-connection", "too-many-headers", "over-64k"} {
		t.Run(kind, func(t *testing.T) {
			r := testRepo(t)
			allowLocal(t, r, "w1")
			e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				c, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer c.Close()
				accept := acceptKey(q.Header.Get("Sec-WebSocket-Key"))
				upgrade, connection := "websocket", "Upgrade"
				extra := ""
				switch kind {
				case "wrong-accept":
					accept = "wrong"
				case "unexpected-protocol":
					extra = "Sec-WebSocket-Protocol: unoffered\r\n"
				case "invalid-upgrade":
					upgrade = "websocket, other"
				case "invalid-connection":
					connection = "Upgrade, keep-alive"
				case "too-many-headers":
					extra = strings.Repeat("X-Owned: a\r\n", 125)
				case "over-64k":
					extra = "X-Owned: " + strings.Repeat("a", 65536) + "\r\n"
				}
				io.WriteString(c, fmt.Sprintf("HTTP/1.1 101 Switching Protocols\r\nUpgrade: %s\r\nConnection: %s\r\nSec-WebSocket-Accept: %s\r\n%s\r\n", upgrade, connection, accept, extra))
			}))
			defer peer.Close()
			in := ExecuteRequest{URL: "ws" + strings.TrimPrefix(peer.URL, "http"), Method: "GET"}
			if kind == "missing-protocol" {
				in.Headers = []any{map[string]any{"key": "Sec-WebSocket-Protocol", "value": "chat"}}
			}
			p, err := e.PrepareWebSocket(context.Background(), "w1", Actor{UserID: "alice"}, in)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			c, err := p.OpenWebSocket()
			if c != nil {
				c.Close()
			}
			if err == nil || err.Error() != "WebSocket handshake failed; check the server URL, TLS certificate and authorization" {
				t.Fatal("malicious handshake accepted", kind, err)
			}
		})
	}
}
func TestStreamSourceRequiredHeaderRequestAndDuplicateLastValue(t *testing.T) {
	q, _ := http.NewRequest("GET", "ws://owned.invalid/path?q=x", nil)
	q.Header.Add("Connection", "first")
	q.Header.Add("Connection", "last")
	q.Header.Add("User-Agent", "explicit")
	raw, h, err := sourceHandshakeRequest(q, "key")
	if err != nil {
		t.Fatal(err)
	}
	if h.Get("Connection") != "last" || !strings.Contains(string(raw), "Connection: last\r\n") || strings.Contains(string(raw), "first") {
		t.Fatal(string(raw), h)
	}
	q.Header.Set("X-Bad", "line\r\nInjected: x")
	if _, _, err = sourceHandshakeRequest(q, "key"); err == nil {
		t.Fatal("CRLF accepted")
	}
}
