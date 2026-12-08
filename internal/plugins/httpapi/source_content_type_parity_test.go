package httpapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"otto/internal/identity"
)

// Rust plugins.rs uses HeaderValue::to_str() for Content-Type in BOTH
// directions. Legal HTTP obs-text is not a textual Rust HeaderValue: request
// metadata is omitted and response metadata falls back to octet-stream.
func TestPluginProxySourceRequestContentTypeTextBoundary(t *testing.T) {
	for _, tc := range []struct{ name, contentType, want string }{
		{"ordinary ASCII", "application/json", "application/json"},
		{"source permits horizontal tab", "application/x-plugin;\tcharset=utf-8", "application/x-plugin;\tcharset=utf-8"},
		{"legal HTTP obs-text omitted", "application/x-plugin; name=\x80", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan string, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received <- r.Header.Get("Content-Type")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, "{\"real\":true}")
			}))
			defer upstream.Close()
			client := proxyClient()
			defer client.CloseIdleConnections()
			h := sourceForwardFixture(t, upstream, client)
			request := httptest.NewRequest(http.MethodPost, "/", nil)
			request.Header.Set("Content-Type", tc.contentType)
			reply := httptest.NewRecorder()
			h.proxy(reply, request, "fixture", "real-plugin-path", identity.User{})
			if reply.Code != http.StatusCreated || reply.Body.String() != "{\"real\":true}" {
				t.Fatalf("proxy changed status/body: %d %q", reply.Code, reply.Body.String())
			}
			if got := <-received; got != tc.want {
				t.Fatalf("plugin received Content-Type %q; source sends %q", got, tc.want)
			}
		})
	}
}

func TestPluginProxySourceResponseContentTypeTextBoundary(t *testing.T) {
	for _, tc := range []struct{ name, contentType, want string }{
		{"ordinary ASCII", "application/json", "application/json"},
		{"source permits horizontal tab", "application/x-plugin;\tcharset=utf-8", "application/x-plugin;\tcharset=utf-8"},
		{"legal HTTP obs-text falls back", "application/x-plugin; name=\xff", "application/octet-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, "real-plugin-result")
			}))
			defer upstream.Close()
			client := proxyClient()
			defer client.CloseIdleConnections()
			h := sourceForwardFixture(t, upstream, client)
			reply := httptest.NewRecorder()
			h.proxy(reply, httptest.NewRequest(http.MethodGet, "/", nil), "fixture", "real-plugin-path", identity.User{})
			if reply.Code != http.StatusAccepted || reply.Body.String() != "real-plugin-result" {
				t.Fatalf("proxy changed status/body: %d %q", reply.Code, reply.Body.String())
			}
			if got := reply.Header().Get("Content-Type"); got != tc.want {
				t.Fatalf("caller received Content-Type %q; source sends %q", got, tc.want)
			}
		})
	}
}
