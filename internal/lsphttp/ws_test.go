package lsphttp

import (
	"bufio"
	"context"
	"encoding/json"
	ws "github.com/gorilla/websocket"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"otto/internal/auth"
	"otto/internal/lsp"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type pipeWriter struct {
	*httptest.ResponseRecorder
	conn     net.Conn
	reader   *bufio.Reader
	hijacked bool
}

func (w *pipeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return w.conn, bufio.NewReadWriter(w.reader, bufio.NewWriter(w.conn)), nil
}
func memorySocket(t *testing.T, h http.Handler, path, token string) (*ws.Conn, <-chan struct{}) {
	t.Helper()
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer server.Close()
		reader := bufio.NewReader(server)
		r, e := http.ReadRequest(reader)
		if e != nil {
			return
		}
		w := &pipeWriter{ResponseRecorder: httptest.NewRecorder(), conn: server, reader: reader}
		h.ServeHTTP(w, r)
		if !w.hijacked {
			_ = w.Result().Write(server)
		}
	}()
	u, _ := url.Parse("ws://memory" + path)
	headers := http.Header{}
	headers.Set("Sec-WebSocket-Protocol", "otto-bearer, "+token)
	c, response, e := ws.NewClient(client, u, headers, 1024, 1024)
	if e != nil {
		client.Close()
		if response != nil {
			t.Fatal(response.Status, e)
		}
		t.Fatal(e)
	}
	if c.Subprotocol() != "otto-bearer" {
		t.Fatal(c.Subprotocol())
	}
	t.Cleanup(func() {
		c.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("socket did not join")
		}
	})
	return c, done
}
func preflight(h http.Handler, path, protocol string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Connection", "upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Key", "key")
	if protocol != "" {
		r.Header.Set("Sec-WebSocket-Protocol", protocol)
	}
	w := &pipeWriter{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, r)
	return w.ResponseRecorder
}
func TestLSPWebSocketSourceExtractorTokenAndCredentialOrder(t *testing.T) {
	f := setup(t)
	if w := call(f.h, "GET", "/ws/lsp", "", false); w.Code != 400 {
		t.Fatal(w.Code)
	}
	if w := preflight(f.h, "/ws/lsp?token=legacy", ""); w.Code != 401 || !strings.Contains(w.Body.String(), "missing token") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, actor := range []auth.Context{{Scope: &auth.SessionScope{}}, {MCPOnly: true}, {ManagedSessionID: func() *string { s := "agent"; return &s }()}, {MCPSessionID: func() *string { s := "agent"; return &s }()}} {
		f.actor = actor
		if w := preflight(f.h, "/ws/lsp", "otto-bearer, token"); w.Code != 403 || !strings.Contains(w.Body.String(), "this credential cannot open a language server") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	f.actor = auth.Context{}
	if w := preflight(f.h, "/ws/lsp", "otto-bearer, token"); w.Code != 400 || !strings.Contains(w.Body.String(), "missing ?lang=") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestLSPWebSocketSourceUnavailableAfterRootPermission(t *testing.T) {
	f := setup(t)
	path := "/ws/lsp?lang=go&root=" + url.QueryEscape(f.root)
	if w := preflight(f.h, path, "otto-bearer, token"); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	f.actor.EffectiveUser.IsRoot = false
	outside := t.TempDir()
	path = "/ws/lsp?lang=not-a-language&root=" + url.QueryEscape(outside)
	if w := preflight(f.h, path, "otto-bearer, token"); w.Code != 403 {
		t.Fatal("server availability leaked beforepermission", w.Code, w.Body.String())
	}
	path = "/ws/lsp?lang=Go&root=" + url.QueryEscape(f.root)
	if w := preflight(f.h, path, "otto-bearer, token"); w.Code != 400 || !strings.Contains(w.Body.String(), "unknown language: 'Go'") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestLSPWebSocketMemoryRelayInitPositionsAndCloseIO(t *testing.T) {
	f := setup(t)
	bin := t.TempDir()
	if e := os.WriteFile(filepath.Join(bin, "gopls"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	f.h.o.Registry = lsp.NewRegistry([]string{"PATH=" + bin})
	old := f.h.o.Pool
	old.Close(context.Background())
	var spawns atomic.Int64
	pool, e := lsp.NewPool(context.Background(), lsp.PoolOptions{Spawn: func(_ context.Context, k lsp.PoolKey, _ string, _ []string) (lsp.ServerIO, error) {
		if k.Owner != "u" || k.Root != f.root {
			t.Error(k)
		}
		spawns.Add(1)
		a, b := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer b.Close()
			r := bufio.NewReader(b)
			for {
				body, e := lsp.ReadMessage(r)
				if e != nil {
					return
				}
				var msg map[string]json.RawMessage
				json.Unmarshal(body, &msg)
				if len(msg["id"]) > 0 {
					out, _ := json.Marshal(map[string]any{"id": msg["id"], "result": msg["params"]})
					if lsp.WriteMessage(b, out) != nil {
						return
					}
				}
			}
		}()
		return lsp.ServerIO{Reader: a, Writer: a, Close: func(ctx context.Context) error {
			a.Close()
			b.Close()
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	f.h.o.Pool = pool
	c, done := memorySocket(t, f.h, "/ws/lsp?lang=go&root="+url.QueryEscape(f.root), "token")
	payload := `{"jsonrpc":"2.0","id":"client-id","method":"initialize","params":{"position":{"line":2,"character":4},"text":"🦀"}}`
	if e = c.WriteMessage(ws.TextMessage, []byte(payload)); e != nil {
		t.Fatal(e)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	_, body, e := c.ReadMessage()
	if e != nil || !strings.Contains(string(body), `"id":"client-id"`) || !strings.Contains(string(body), `"character":4`) {
		t.Fatal(string(body), e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e = f.h.Close(ctx); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Close did not join socket")
	}
	if spawns.Load() != 1 || pool.LiveServers() != 0 {
		t.Fatal("server ownership retained")
	}
}
func TestLSPSourcePermissiveFormQueryBeforeAuthentication(t *testing.T) {
	f := setup(t)
	for _, path := range []string{"/ws/lsp?lang=go&root=literal;directory", "/ws/lsp?lang=go&root=%ZZ", "/ws/lsp?lang=go&root=%FF", "/ws/lsp?ignored=%ZZ&lang=go"} {
		if w := preflight(f.h, path, ""); w.Code != 401 {
			t.Fatal("source permissive form extraction changed", path, w.Code, w.Body.String())
		}
	}
	if w := preflight(f.h, "/ws/lsp?l%61ng=go&lang=go", ""); w.Code != 400 || !strings.Contains(w.Body.String(), "duplicate field `lang`") {
		t.Fatal("source duplicate query field order", w.Code, w.Body.String())
	}
}
