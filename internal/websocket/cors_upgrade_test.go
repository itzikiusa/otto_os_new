package websocket

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ws "github.com/gorilla/websocket"
	"otto/internal/hostguard"
)

type corsUpgradeWrapper struct{ http.ResponseWriter }

func (w corsUpgradeWrapper) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w corsUpgradeWrapper) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.ResponseWriter.(http.Hijacker).Hijack()
}

// Tower wraps the completed 101, appending Vary and replacing selected CORS
// headers. Gorilla must receive those headers explicitly before hijacking.
func TestCORSUpgradeResponseHeaders(t *testing.T) {
	guard := hostguard.New(hostguard.Options{LookupEnv: func(string) string { return "" }, LocalHostname: func(context.Context) (string, error) { return "", nil }})
	for _, origin := range []string{"http://localhost:5173", "https://untrusted.example.test", ""} {
		t.Run(origin, func(t *testing.T) {
			handler := guard.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Add("Vary", "accept-encoding")
				// Handshake-owned fields and unrelated headers are not a response-header
				// source for the adapter, even when an inner handler writes them.
				w.Header().Set("Sec-WebSocket-Accept", "wrong")
				w.Header().Set("Content-Length", "123")
				w.Header().Set("X-Unrelated", "not-a-CORS-header")
				c, err := UpgradeProtocol(corsUpgradeWrapper{w}, r, nil, 0, "otto-bearer")
				if err == nil {
					c.Close()
				}
			}))
			server := httptest.NewServer(handler)
			defer server.Close()
			h := http.Header{}
			if origin != "" {
				h.Set("Origin", origin)
			}
			d := ws.Dialer{Subprotocols: []string{"otto-bearer"}}
			c, response, err := d.Dial("ws"+strings.TrimPrefix(server.URL, "http"), h)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			want := ""
			if origin == "http://localhost:5173" {
				want = origin
			}
			if response.StatusCode != 101 || response.Header.Get("Access-Control-Allow-Origin") != want {
				t.Fatalf("status/allow: %d %v", response.StatusCode, response.Header)
			}
			if got := response.Header.Values("Vary"); len(got) != 2 || got[0] != "accept-encoding" || got[1] != "origin, access-control-request-method, access-control-request-headers" {
				t.Fatalf("Vary: %q", got)
			}
			if response.Header.Get("Access-Control-Expose-Headers") != "etag,traceparent,x-otto-route" {
				t.Fatal(response.Header)
			}
			if response.Header.Get("Content-Length") != "" || response.Header.Get("X-Unrelated") != "" || response.Header.Get("Sec-WebSocket-Accept") == "wrong" {
				t.Fatal("reflected arbitrary handshake headers", response.Header)
			}
			if c.Subprotocol() != "otto-bearer" {
				t.Fatal("subprotocol lost")
			}
		})
	}
}
