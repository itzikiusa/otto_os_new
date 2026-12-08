package daemon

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
	"otto/internal/lsp"
	"otto/internal/secrets"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type lspAppPipeWriter struct {
	*httptest.ResponseRecorder
	conn     net.Conn
	reader   *bufio.Reader
	hijacked bool
}

func (w *lspAppPipeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return w.conn, bufio.NewReadWriter(w.reader, bufio.NewWriter(w.conn)), nil
}
func lspAppMemorySocket(t *testing.T, h http.Handler, path, token string) (*ws.Conn, <-chan struct{}) {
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
		w := &lspAppPipeWriter{ResponseRecorder: httptest.NewRecorder(), conn: server, reader: reader}
		h.ServeHTTP(w, r)
		if !w.hijacked {
			_ = w.Result().Write(server)
		}
	}()
	u, _ := url.Parse("ws://localhost" + path)
	header := http.Header{}
	header.Set("Sec-WebSocket-Protocol", "otto-bearer, "+token)
	c, response, e := ws.NewClient(client, u, header, 1024, 1024)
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
			t.Error("actual App LSP socket outlived handler")
		}
	})
	return c, done
}
func TestIntegratedLSPRoutesUseActualManagerPolicyAndCapturedRegistry(t *testing.T) {
	f, token, wsid := workbenchActualFixture(t)
	if f.app.lsp == nil || f.app.lsp.manager != f.app.sessions || f.app.lsp.pool.LiveServers() != 0 {
		t.Fatal("LSP must borrow actual Manager and remain lazy")
	}
	for _, method := range []string{"GET", "BREW"} {
		status(t, call(t, f.app.handler, method, "/api/v1/lsp/capabilities", "", "", nil), 401)
	}
	w := call(t, f.app.handler, "GET", "/api/v1/lsp/capabilities", "", token, nil)
	status(t, w, 200)
	if strings.Count(w.Body.String(), `"lang":`) != 10 {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, f.app.handler, "BREW", "/api/v1/lsp/capabilities", "", token, nil), 405)
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+wsid+"/lsp/install", `{"langs":["Go"]}`, token, nil), 400)
	status(t, call(t, f.app.handler, "GET", "/ws/lsp", "", "", nil), 400)
	_, limited := seedAccount(t, f, "lsp-viewer", false)
	status(t, call(t, f.app.handler, "GET", "/api/v1/lsp/capabilities", "", limited, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+wsid+"/lsp/install", `{`, limited, nil), 403)
}
func TestIntegratedLSPActualAppMemorySocketAndShutdownJoin(t *testing.T) {
	ctx := context.Background()
	store, e := featureFixtureStore(ctx, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	o := privateFixtureFacts(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.Usage = privateUsageAdapters(o.Home)
	o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	o.Browser = privateBrowserAdapters(t)
	bin := t.TempDir()
	if e = os.WriteFile(filepath.Join(bin, "gopls"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	o.Environment = []string{"PATH=" + bin}
	var spawns atomic.Int64
	o.LSP = &LSPAdapters{Spawn: func(_ context.Context, k lsp.PoolKey, command string, args []string) (lsp.ServerIO, error) {
		if command != filepath.Join(bin, "gopls") || len(args) != 0 {
			t.Error("captured registry not used", command, args)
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
				if len(msg["id"]) != 0 {
					out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg["id"], "result": msg["params"]})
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
	}}
	app, e := newApplication(ctx, store, o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(app.Close)
	f := &bootFixture{app, store, o}
	user, token := seedAccount(t, f, "lsp-owner", true)
	root := t.TempDir()
	w, e := workspaces.New(store).Create(ctx, "LSP", root, user.ID)
	if e != nil {
		t.Fatal(e)
	}
	_ = w
	if app.lsp.manager != app.sessions || app.lsp.executor != nil || spawns.Load() != 0 {
		t.Fatal("constructor spawned server or substituted Manager")
	}
	path := "/ws/lsp?lang=go&root=" + url.QueryEscape(root)
	a, adone := lspAppMemorySocket(t, app.handler, path, token)
	b, bdone := lspAppMemorySocket(t, app.handler, path, token)
	for _, c := range []*ws.Conn{a, b} {
		if e = c.WriteMessage(ws.TextMessage, []byte(`{"jsonrpc":"2.0","id":"initial","method":"initialize","params":{"position":{"line":1,"character":4},"text":"🦀"}}`)); e != nil {
			t.Fatal(e)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		_, raw, e := c.ReadMessage()
		if e != nil || !strings.Contains(string(raw), `"id":"initial"`) || !strings.Contains(string(raw), `"character":4`) {
			t.Fatal(string(raw), e)
		}
	}
	if spawns.Load() != 1 || app.lsp.pool.LiveServers() != 1 {
		t.Fatal("actual App sockets did not share server")
	}
	closed := make(chan struct{})
	go func() { app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("App Close stuck on LSP")
	}
	for _, done := range []<-chan struct{}{adone, bdone} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("LSP socket outlived App Close")
		}
	}
	if app.lsp.pool.LiveServers() != 0 {
		t.Fatal("LSP pool survived shutdown")
	}
	if e = store.Reader.Ping(); e != nil {
		t.Fatal("borrowed Store closed", e)
	}
}
func TestLSPServerConstructorCapturesPrivateAdapter(t *testing.T) {
	o := privateFixtureFacts(t)
	o.LSP = &LSPAdapters{Spawn: func(context.Context, lsp.PoolKey, string, []string) (lsp.ServerIO, error) { return lsp.ServerIO{}, nil }}
	server, e := NewWithOptions(testConfig(t), o)
	if e != nil {
		t.Fatal(e)
	}
	o.LSP.Spawn = nil
	if server.options.LSP == nil || server.options.LSP.Spawn == nil {
		t.Fatal("server retained caller-mutable LSP adapter")
	}
}
func TestIntegratedLSPCapturedCustomLogRootKeepsSourceNonRootDeny(t *testing.T) {
	for _, explicit := range []bool{true, false} {
		t.Run(map[bool]string{true: "selected-logdir", false: "captured-environment"}[explicit], func(t *testing.T) {
			ctx := context.Background()
			store, e := featureFixtureStore(ctx, t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { store.Close() })
			o := privateFixtureFacts(t)
			o.apiOrigin = "http://127.0.0.1:65535"
			o.Secrets = secrets.NewFileStore(t.TempDir())
			o.Usage = privateUsageAdapters(o.Home)
			o.Kubernetes = privateKubernetesAdapters(t, o.Home)
			o.Browser = privateBrowserAdapters(t)
			workspaceRoot := t.TempDir()
			logs := filepath.Join(workspaceRoot, "customlogs")
			if e = os.Mkdir(logs, 0700); e != nil {
				t.Fatal(e)
			}
			o.Environment = []string{"PATH=" + t.TempDir(), "OTTO_LOG_DIR=" + logs}
			if explicit {
				o.logDir = logs
			}
			o.LSP = &LSPAdapters{Spawn: func(context.Context, lsp.PoolKey, string, []string) (lsp.ServerIO, error) {
				t.Error("root authorization must precede spawning")
				return lsp.ServerIO{}, nil
			}}
			app, e := newApplication(ctx, store, o)
			if e != nil {
				t.Fatal(e)
			}
			t.Cleanup(app.Close)
			f := &bootFixture{app, store, o}
			user, token := seedAccount(t, f, "lsp-log-viewer", false)
			if _, e = workspaces.New(store).Create(ctx, "Logs contained in member workspace", workspaceRoot, user.ID); e != nil {
				t.Fatal(e)
			}
			r := httptest.NewRequest("GET", "http://localhost/ws/lsp?lang=Go&root="+url.QueryEscape(logs), nil)
			r.RemoteAddr = "127.0.0.1:1234"
			for key, value := range map[string]string{"Connection": "upgrade", "Upgrade": "websocket", "Sec-WebSocket-Key": "key", "Sec-WebSocket-Version": "13", "Sec-WebSocket-Protocol": "otto-bearer, " + token} {
				r.Header.Set(key, value)
			}
			w := &lspAppPipeWriter{ResponseRecorder: httptest.NewRecorder()}
			app.handler.ServeHTTP(w, r)
			if w.Code != 403 || !strings.Contains(w.Body.String(), "holds credentials or Otto's own state") {
				t.Fatal("captured custom logroot source deny lost", w.Code, w.Body.String())
			}
		})
	}
}
