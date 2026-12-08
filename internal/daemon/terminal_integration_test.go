package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	ws "github.com/gorilla/websocket"
	"otto/internal/auth"
	"otto/internal/pty"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/websocket"
	"otto/internal/workspaces"
)

type mountedTerminalFixture struct {
	boot      *bootFixture
	transport *websocket.Terminal
	router    *gin.Engine
	server    *httptest.Server
	session   sessionmodel.Session
	token     string
}

func mountTerminalFixture(t *testing.T) *mountedTerminalFixture {
	t.Helper()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Home = func() (string, bool) { return home, true } })
	u, token := seedAccount(t, f, "terminal-root", true)
	workspace, e := workspaces.New(f.store).Create(context.Background(), "Terminal fixture", home, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	provider := "fixture-shell"
	row, e := f.app.sessions.Create(context.Background(), workspace, u.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: json.RawMessage(`{"pty_cols":90,"pty_rows":28}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `stty -echo; printf 'mount-ready\n'; while IFS= read -r line; do printf 'mount:%s\n' "$line"; done`}, CWD: &home, Env: [][2]string{{"HOME", home}, {"HISTFILE", "/dev/null"}}})
	if e != nil {
		t.Fatal(e)
	}
	router := newRouter()
	h, e := mountTerminal(router, f.store, auth.New(f.store), f.app.sessions, f.options)
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	t.Cleanup(h.Close)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(f.app.sessions.LiveHandle(row.ID).Scrollback(4000)), "mount-ready") {
		if time.Now().After(deadline) {
			t.Fatal("fixture child did not initialize")
		}
		time.Sleep(time.Millisecond)
	}
	// Source status observers may transition immediately after spawn/output.
	// Wait for the exact persisted live state instead of assuming attach wins.
	for {
		current, err := f.app.sessions.Get(context.Background(), row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Status == sessionmodel.Working {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("live fixture did not reach working: %s", current.Status)
		}
		time.Sleep(time.Millisecond)
	}
	return &mountedTerminalFixture{f, h, router, server, row, token}
}
func terminalFrame(t *testing.T, c *ws.Conn, typ string) map[string]any {
	t.Helper()
	for i := 0; i < 50; i++ {
		k, b, e := c.ReadMessage()
		if e != nil {
			t.Fatal(e)
		}
		if k != ws.TextMessage {
			continue
		}
		var v map[string]any
		if json.Unmarshal(b, &v) == nil && v["type"] == typ {
			return v
		}
	}
	t.Fatalf("missing %s", typ)
	return nil
}
func TestDaemonTerminalMountRealAuthPTYAndCloseJoin(t *testing.T) {
	f := mountTerminalFixture(t)
	d := ws.Dialer{Subprotocols: []string{websocket.BearerSubprotocol, f.token}}
	c, response, e := d.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws/term/"+f.session.ID, nil)
	if e != nil {
		t.Fatal(response, e)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if c.Subprotocol() != websocket.BearerSubprotocol {
		t.Fatal(c.Subprotocol())
	}
	if v := terminalFrame(t, c, "status"); v["status"] != "working" {
		t.Fatal(v)
	}
	if v := terminalFrame(t, c, "grid"); v["cols"] != float64(90) || v["rows"] != float64(28) {
		t.Fatal(v)
	}
	if e = c.WriteJSON(map[string]any{"type": "scrollback", "lines": 10}); e != nil {
		t.Fatal(e)
	}
	v := terminalFrame(t, c, "scrollback")
	data, e := base64.StdEncoding.DecodeString(v["data"].(string))
	if e != nil || !strings.Contains(string(data), "mount-ready") {
		t.Fatal(v, e)
	}
	if e = c.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString([]byte("fixture-input\n"))}); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(string(f.boot.app.sessions.LiveHandle(f.session.ID).Scrollback(4000)), "mount:fixture-input") {
		if time.Now().After(deadline) {
			t.Fatal("actual input not delivered")
		}
		time.Sleep(time.Millisecond)
	}
	f.transport.Close()
	if f.boot.app.sessions.AttachedCount(f.session.ID) != 0 {
		t.Fatal("terminal close did not join viewer cleanup")
	}
	closed := false
	for i := 0; i < 50; i++ {
		if _, _, e = c.ReadMessage(); e != nil {
			var network net.Error
			if errors.As(e, &network) && network.Timeout() {
				t.Fatal("closed transport retained connection", e)
			}
			closed = true
			break
		}
	}
	if !closed {
		t.Fatal("closed transport retained connection")
	}

	if !f.boot.app.sessions.IsLive(f.session.ID) {
		t.Fatal("socket close killed borrowed manager process")
	}
}
func TestDaemonTerminalAuthBeforeUpgradeAndSharedLimits(t *testing.T) {
	f := mountTerminalFixture(t)
	path := "/ws/term/" + f.session.ID
	for _, method := range []string{"GET", "HEAD"} {
		w := call(t, f.router, method, path, "", "", nil)
		status(t, w, 401)
		w = call(t, f.router, method, path, "", "", func(r *http.Request) {
			r.Header.Set("Sec-WebSocket-Protocol", websocket.BearerSubprotocol+", "+f.token)
		})
		want := 400
		if method == "HEAD" {
			want = 405
		}
		status(t, w, want)
	}
	ip := netip.MustParseAddr("127.0.0.1")
	for i := 0; i < 10; i++ {
		f.boot.options.AuthLimits.RecordShareFailure(ip)
	}
	w := call(t, f.router, "GET", path, "", "", func(r *http.Request) {
		r.Header.Set("Sec-WebSocket-Protocol", websocket.BearerSubprotocol+", invalid-fixture-token")
	})
	status(t, w, 429)
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing shared lockout hint")
	}
	w = call(t, f.router, "GET", path, "", "", func(r *http.Request) {
		r.Header.Set("Sec-WebSocket-Protocol", websocket.BearerSubprotocol+", "+f.token)
	})
	status(t, w, 400)
}
func TestDaemonTerminalPathDecodesOnceAndRejectsInvalidUTF8(t *testing.T) {
	f := mountTerminalFixture(t)
	_, e := f.boot.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) SELECT 'literal%41',workspace_id,kind,provider,title,'exited',cwd,created_by,created_at,last_active_at,'{}' FROM sessions WHERE id=?`, f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := call(t, f.router, "GET", "/ws/term/literal%2541", "", "", func(r *http.Request) {
		r.Header.Set("Sec-WebSocket-Protocol", websocket.BearerSubprotocol+", "+f.token)
	})
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "Connection header") {
		t.Fatal("ID was double decoded", w.Body.String())
	}
	w = call(t, f.router, "GET", "/ws/term/%FF", "", "", nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "percent-decode invalid UTF-8") {
		t.Fatal(w.Body.String())
	}
}

func TestDaemonTerminalEncodedSlashIDUsesExistingEscapedRouter(t *testing.T) {
	f := mountTerminalFixture(t)
	_, e := f.boot.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) SELECT 'literal/id',workspace_id,kind,provider,title,'exited',cwd,created_by,created_at,last_active_at,'{}' FROM sessions WHERE id=?`, f.session.ID)
	if e != nil {
		t.Fatal(e)
	}
	w := call(t, f.router, "GET", "/ws/term/literal%2Fid", "", "", func(r *http.Request) {
		r.Header.Set("Sec-WebSocket-Protocol", websocket.BearerSubprotocol+", "+f.token)
	})
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "Connection header") {
		t.Fatal(w.Body.String())
	}
}

// Source otto-sessions/src/ws.rs2063-2080 re-reads current persisted status;
// it does not replace it with Running. View-only attach also does not resume.
func TestDaemonTerminalViewOnlyInitialRunningStatusWithoutResume(t *testing.T) {
	f := mountTerminalFixture(t)
	row, err := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.session.WorkspaceID, Kind: sessionmodel.Connection, Provider: "fixture-shell", Title: "Persisted running fixture", CWD: f.session.CWD, CreatedBy: f.session.CreatedBy, Meta: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != sessionmodel.Running || f.boot.app.sessions.IsLive(row.ID) {
		t.Fatal("invalid persisted-state fixture", row.Status)
	}
	d := ws.Dialer{Subprotocols: []string{websocket.BearerSubprotocol, f.token}}
	c, response, err := d.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws/term/"+row.ID+"?view=1", nil)
	if err != nil {
		t.Fatal(response, err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if v := terminalFrame(t, c, "status"); v["status"] != "running" {
		t.Fatal(v)
	}
	if f.boot.app.sessions.IsLive(row.ID) {
		t.Fatal("view-only attach resumed persisted fixture")
	}
	current, err := f.boot.app.sessions.Get(context.Background(), row.ID)
	if err != nil || current.Status != sessionmodel.Running {
		t.Fatal(current.Status, err)
	}
}
