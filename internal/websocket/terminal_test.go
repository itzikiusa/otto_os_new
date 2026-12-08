package websocket

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/authhttp"
	"otto/internal/events"
	"otto/internal/meta"
	"otto/internal/pty"
	"otto/internal/resourceaccess"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

type terminalFixture struct {
	store   *state.Store
	manager *sessionmanager.Manager
	handler *Terminal
	server  *httptest.Server
	session sessionmodel.Session
	token   string
	auth    *auth.Repo
}

func actualTerminal(t *testing.T, scripts ...string) *terminalFixture {
	t.Helper()
	ctx := context.Background()
	dir, home, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	s, e := state.Open(ctx, filepath.Join(dir, "terminal.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('owner','owner','fixture','owner',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','fixture','/fixture','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','owner','editor')`} {
		if _, e = s.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	bus, e := events.NewBus(1024)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	repo := sessionsrepo.New(s)
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	m := sessionmanager.New(repo, bus, registry, sessionmanager.Options{DataDir: dir, Home: home, Isolated: true})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, e := m.ShutdownAll(ctx); e != nil {
			t.Error(e)
		}
	})
	provider := "fixture-shell"
	script := `stty -echo; printf 'fixture-ready\n'; while IFS= read -r line; do printf 'got:%s\n' "$line"; done`
	if len(scripts) > 0 {
		script = scripts[0]
	}
	session, e := m.Create(ctx, workspaces.Workspace{ID: "w", RootPath: cwd}, "owner", sessionmanager.CreateRequest{Kind: sessionmodel.Connection, Provider: &provider, Meta: json.RawMessage(`{"pty_cols":80,"pty_rows":24}`)}, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", script}, CWD: &cwd, Env: [][2]string{{"HOME", home}}})
	if e != nil {
		t.Fatal(e)
	}
	ar := auth.New(s)
	token, _, e := ar.IssueAPIToken(ctx, "owner", nil)
	if e != nil {
		t.Fatal(e)
	}
	policy, e := NewTerminalPolicy(TerminalPolicyConfig{Authenticator: ar, Roles: access.NewRoleChecker(s), Sessions: m, Throttle: authhttp.NewLimits(nil), CheckResource: resourceaccess.New(s).Check})
	if e != nil {
		t.Fatal(e)
	}
	h, e := NewTerminal(TerminalConfig{Policy: policy, Manager: m, Reauth: NewReauthRegistry(), ResourceBound: resourceaccess.ResourceBound})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeSession(w, r, session.ID) }))
	t.Cleanup(server.Close)
	t.Cleanup(h.Close)
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(m.LiveHandle(session.ID).Scrollback(4000)), "fixture-ready") {
		if time.Now().After(deadline) {
			t.Fatal("shell did not initialize")
		}
		time.Sleep(time.Millisecond)
	}
	return &terminalFixture{s, m, h, server, session, token, ar}
}
func (f *terminalFixture) dial(t *testing.T, token, query string) *ws.Conn {
	t.Helper()
	d := ws.Dialer{Subprotocols: []string{BearerSubprotocol, token}}
	c, _, e := d.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+query, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	return c
}
func readTerminal(t *testing.T, c *ws.Conn, typ string) map[string]any {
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
func TestTerminalRealShellStatusGridSnapshotInputSearch(t *testing.T) {
	f := actualTerminal(t)
	// Source ws.rs2066 reloads the current row for the first frame; the
	// manager's immediate interval tick marks fresh output Working. Establish
	// that exact real state before attaching instead of racing it with an
	// unconditional Running expectation. This is an authored Go fixture change,
	// not a relaxation of a pinned source assertion.
	stateDeadline := time.Now().Add(3 * time.Second)
	for {
		row, err := f.manager.Get(context.Background(), f.session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status == sessionmodel.Working {
			break
		}
		if row.Status != sessionmodel.Running || time.Now().After(stateDeadline) {
			t.Fatalf("fixture did not reach source fresh-output Working state: %s", row.Status)
		}
		time.Sleep(time.Millisecond)
	}
	c := f.dial(t, f.token, "")
	if v := readTerminal(t, c, "status"); v["status"] != "working" {
		t.Fatal(v)
	}
	if row, err := f.manager.Get(context.Background(), f.session.ID); err != nil || row.Status != sessionmodel.Working {
		t.Fatalf("first frame diverged from actual manager row: %s %v", row.Status, err)
	}
	if v := readTerminal(t, c, "grid"); v["cols"] != float64(80) || v["rows"] != float64(24) || v["owner"] != "none" {
		t.Fatal(v)
	}
	c.WriteJSON(map[string]any{"type": "scrollback", "lines": 0})
	v := readTerminal(t, c, "scrollback")
	data, e := base64.StdEncoding.DecodeString(v["data"].(string))
	if e != nil || !strings.Contains(string(data), "fixture-ready") || v["epoch"] == float64(0) {
		t.Fatal(v, e)
	}
	c.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString([]byte("hello\n"))})
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(string(f.manager.LiveHandle(f.session.ID).Scrollback(4000)), "got:hello") {
		if time.Now().After(deadline) {
			t.Fatal("keystroke not delivered")
		}
		time.Sleep(time.Millisecond)
	}
	c.WriteJSON(map[string]any{"type": "search", "query": "got:hello"})
	v = readTerminal(t, c, "search_result")
	if len(v["matches"].([]any)) != 1 {
		t.Fatal(v)
	}
	c.WriteJSON(map[string]any{"type": "resize", "cols": 93, "rows": 31})
	v = readTerminal(t, c, "grid")
	for v["cols"] != float64(93) {
		v = readTerminal(t, c, "grid")
	}
	if v["owner"] != "self" {
		t.Fatal(v)
	}
	c.WriteJSON(map[string]any{"type": "probe", "id": 17})
	if v = readTerminal(t, c, "probe_ack"); v["id"] != float64(17) || v["echo"] == nil {
		t.Fatal(v)
	}
}
func TestTerminalBinarySnapshotCreditEvictionAndClose(t *testing.T) {
	f := actualTerminal(t)
	c := f.dial(t, f.token, "")
	readTerminal(t, c, "status")
	readTerminal(t, c, "grid")
	c.WriteJSON(map[string]any{"type": "credit", "window": 1, "binary_snapshots": true})
	if v := readTerminal(t, c, "credit"); v["window"] != float64(CreditWindowMin) {
		t.Fatal(v)
	}
	c.WriteJSON(map[string]any{"type": "resync", "lines": 3})
	v := readTerminal(t, c, "scrollback")
	if v["binary"] != true {
		t.Fatal(v)
	}
	kind, b, e := c.ReadMessage()
	if e != nil || kind != ws.BinaryMessage || float64(len(b)) != v["len"] {
		t.Fatal(kind, len(b), e, v)
	}
	f.manager.Evict(f.session.ID)
	readTerminal(t, c, "terminated")
	if _, _, e = c.ReadMessage(); e == nil {
		t.Fatal("evicted socket survived")
	}
	if f.manager.LiveHandle(f.session.ID) == nil {
		t.Fatal("viewer eviction killed process")
	}
	f.handler.Close()
	if f.manager.AttachedCount(f.session.ID) != 0 {
		t.Fatal("viewer lease leaked")
	}
}
func TestTerminalShareViewerCannotTypeOrResize(t *testing.T) {
	f := actualTerminal(t)
	token, _, e := f.auth.IssueShareToken(context.Background(), "owner", f.session.ID, auth.Viewer, 60, nil)
	if e != nil {
		t.Fatal(e)
	}
	c := f.dial(t, token, "?view=1")
	readTerminal(t, c, "status")
	readTerminal(t, c, "grid")
	c.WriteJSON(map[string]any{"type": "input", "data": "eAo="})
	v := readTerminal(t, c, "error")
	if v["code"] != "forbidden" {
		t.Fatal(v)
	}
	c.WriteJSON(map[string]any{"type": "resize", "cols": 111, "rows": 44})
	c.WriteJSON(map[string]any{"type": "probe", "id": 2})
	readTerminal(t, c, "probe_ack")
	cols, rows := f.manager.LiveHandle(f.session.ID).Size()
	if cols != 80 || rows != 24 {
		t.Fatal(cols, rows)
	}
}
func TestTerminalAuthMiddlewarePrecedesUpgradeExtractor(t *testing.T) {
	f := actualTerminal(t)
	w := httptest.NewRecorder()
	f.handler.ServeSession(w, httptest.NewRequest("GET", "/", nil), f.session.ID)
	if w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Sec-WebSocket-Protocol", BearerSubprotocol+", "+f.token)
	w = httptest.NewRecorder()
	f.handler.ServeSession(w, r, f.session.ID)
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestTerminalSnapshotAfterExitDoesNotRepeatExit(t *testing.T) {
	f := actualTerminal(t)
	c := f.dial(t, f.token, "")
	readTerminal(t, c, "status")
	readTerminal(t, c, "grid")
	c.WriteJSON(map[string]any{"type": "input", "data": "BA=="})
	readTerminal(t, c, "exit")
	c.WriteJSON(map[string]any{"type": "scrollback", "lines": 5})
	readTerminal(t, c, "scrollback")
	c.WriteJSON(map[string]any{"type": "probe", "id": 9})
	for i := 0; i < 20; i++ {
		kind, b, e := c.ReadMessage()
		if e != nil {
			t.Fatal(e)
		}
		if kind != ws.TextMessage {
			continue
		}
		var v map[string]any
		if json.Unmarshal(b, &v) != nil {
			continue
		}
		if v["type"] == "exit" {
			t.Fatal("snapshot rearmed the already-consumed exit watch")
		}
		if v["type"] == "probe_ack" {
			return
		}
	}
	t.Fatal("missing ordering probe")
}
func TestTerminalRevivesRealReplacementProcessWithNewEpoch(t *testing.T) {
	f := actualTerminal(t)
	f.handler.revive = 10 * time.Millisecond
	c := f.dial(t, f.token, "")
	readTerminal(t, c, "status")
	readTerminal(t, c, "grid")
	c.WriteJSON(map[string]any{"type": "scrollback", "lines": 3})
	old := readTerminal(t, c, "scrollback")["epoch"]
	c.WriteJSON(map[string]any{"type": "input", "data": "BA=="})
	readTerminal(t, c, "exit")
	cwd := f.session.CWD
	_, e := f.manager.Restart(context.Background(), f.session.ID, &pty.CommandSpec{Program: "/bin/sh", Args: []string{"-c", `stty -echo; printf 'replacement-ready\n'; while IFS= read -r line; do printf 'new:%s\n' "$line"; done`}, CWD: &cwd, Env: [][2]string{{"HOME", cwd}}})
	if e != nil {
		t.Fatal(e)
	}
	v := readTerminal(t, c, "status")
	if v["status"] != "running" {
		t.Fatal(v)
	}
	v = readTerminal(t, c, "scrollback")
	if v["epoch"] == old {
		t.Fatal("revival retained dead epoch")
	}
	c.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString([]byte("test\n"))})
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(string(f.manager.LiveHandle(f.session.ID).Scrollback(4000)), "new:test") {
		if time.Now().After(deadline) {
			t.Fatal("input was not delivered to visible replacement")
		}
		time.Sleep(time.Millisecond)
	}
}
func TestTerminalActualTokenRevocationClosesViewerWithoutKillingProcess(t *testing.T) {
	f := actualTerminal(t)
	c := f.dial(t, f.token, "")
	readTerminal(t, c, "status")
	readTerminal(t, c, "grid")
	tokens, e := f.auth.ListAPITokens(context.Background(), "owner")
	if e != nil || len(tokens) != 1 {
		t.Fatal(tokens, e)
	}
	if _, e = f.auth.RevokeAPIToken(context.Background(), "owner", tokens[0].ID); e != nil {
		t.Fatal(e)
	}
	c.SetReadDeadline(time.Now().Add(7 * time.Second))
	for {
		_, _, e = c.ReadMessage()
		if e != nil {
			var closed *ws.CloseError
			if !errors.As(e, &closed) {
				t.Fatal("socket was not promptly closed", e)
			}
			break
		}
	}
	if f.manager.LiveHandle(f.session.ID) == nil {
		t.Fatal("credential revocation killed process")
	}
}

func TestTerminalNormalDisconnectDrainsAlreadyQueuedInput(t *testing.T) {
	f := actualTerminal(t, `stty raw -echo; printf 'fixture-ready\n'; sleep 0.2; head -c 262144 > payload.bin; sleep 1`)
	c := f.dial(t, f.token, "")
	readTerminal(t, c, "status")
	readTerminal(t, c, "grid")
	payload := bytes.Repeat([]byte{'x'}, 131072)
	if e := c.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString(payload)}); e != nil {
		t.Fatal(e)
	}
	c.WriteJSON(map[string]any{"type": "probe", "id": 22})
	readTerminal(t, c, "probe_ack")
	if e := c.WriteJSON(map[string]any{"type": "input", "data": base64.StdEncoding.EncodeToString(payload)}); e != nil {
		t.Fatal(e)
	}
	payload = append(payload, payload...)
	if e := c.WriteMessage(ws.CloseMessage, ws.FormatCloseMessage(ws.CloseNormalClosure, "")); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, e := os.ReadFile(filepath.Join(f.session.CWD, "payload.bin"))
		if e == nil && bytes.Equal(data, payload) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("normal close discarded queued input: bytes=%d error=%v", len(data), e)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
