package browserhttp

import (
	"bufio"
	"bytes"
	"context"
	ws "github.com/gorilla/websocket"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/browserlive"
	"strings"
	"testing"
	"time"
)

type livePipeWriter struct {
	*httptest.ResponseRecorder
	conn     net.Conn
	reader   *bufio.Reader
	hijacked bool
}

func (w *livePipeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijacked = true
	return w.conn, bufio.NewReadWriter(w.reader, bufio.NewWriter(w.conn)), nil
}
func liveMemorySocket(t *testing.T, h http.Handler, path, token string) (*ws.Conn, <-chan struct{}) {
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
		w := &livePipeWriter{ResponseRecorder: httptest.NewRecorder(), conn: server, reader: reader}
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
		if response != nil {
			t.Fatal("memory upgrade", response.Status, e)
		}
		t.Fatal(e)
	}
	liveAssert(t, c.Subprotocol() == "otto-bearer", c.Subprotocol())
	t.Cleanup(func() {
		c.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("memory socket did not join")
		}
	})
	return c, done
}
func liveWSFixture(t *testing.T) (liveFixture, *liveFakeSession, string) {
	f := newLiveFixture(t)
	s := &liveFakeSession{live: true, info: browserlive.LiveSessionInfo{TabID: "tab", WorkspaceID: "w", OwnerID: "root"}, viewer: &liveFakeViewer{out: make(chan browserlive.ViewerOut, 64), in: make(chan browserlive.ClientMsg, 1024), drive: make(chan bool, 8), closed: make(chan struct{})}}
	f.provider.started = true
	f.provider.r.sessions["tab"] = s
	token, e := auth.New(f.store).Issue(context.Background(), "root")
	liveAssert(t, e == nil, e)
	return f, s, token
}
func TestLiveWebSocketMemoryFramesAuthRecheckAndNarrowing(t *testing.T) {
	f, s, token := liveWSFixture(t)
	recheck, ping := make(chan time.Time, 8), make(chan time.Time, 8)
	f.h.o.Ticks = func(d time.Duration) (<-chan time.Time, func()) {
		if d == 5*time.Second {
			return recheck, func() {}
		}
		liveAssert(t, d == 30*time.Second, d)
		return ping, func() {}
	}
	client, _ := liveMemorySocket(t, f.h, "/ws/browser/tab/live", token)
	s.viewer.out <- browserlive.ViewerOut{Frame: []byte{1, 2, 3}}
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	kind, b, e := client.ReadMessage()
	liveAssert(t, e == nil && kind == ws.BinaryMessage && bytes.Equal(b, []byte{1, 2, 3}), kind, b, e)
	liveAssert(t, client.WriteMessage(ws.TextMessage, []byte(`{"type":"ack","seq":9}`)) == nil)
	select {
	case m := <-s.viewer.in:
		liveAssert(t, m.Type == "ack" && m.Seq == 9, m)
	case <-time.After(time.Second):
		t.Fatal("ack not handled")
	}
	liveAssert(t, client.WriteMessage(ws.TextMessage, []byte(`{"type":"bad"}`)) == nil)
	_, b, e = client.ReadMessage()
	liveAssert(t, e == nil && strings.Contains(string(b), `"code":"bad_frame"`), string(b), e)
	_, e = f.store.Writer.Exec(`UPDATE users SET is_root=0 WHERE id='root'`)
	liveAssert(t, e == nil, e)
	e = access.NewGrantsRepo(f.store).SetGrants(context.Background(), "root", []access.Grant{{Feature: access.Browser, Capability: access.View}})
	liveAssert(t, e == nil, e)
	recheck <- time.Now()
	select {
	case canDrive := <-s.viewer.drive:
		liveAssert(t, !canDrive, "grant did not narrow")
	case <-time.After(time.Second):
		t.Fatal("grant recheck stalled")
	}
	_, e = f.store.Writer.Exec(`UPDATE users SET is_root=1 WHERE id='root'`)
	liveAssert(t, e == nil, e)
	recheck <- time.Now()
	select {
	case canDrive := <-s.viewer.drive:
		liveAssert(t, !canDrive, "socket rights widened without reconnect")
	case <-time.After(25 * time.Millisecond):
	}
	e = auth.New(f.store).Revoke(context.Background(), token)
	liveAssert(t, e == nil, e)
	recheck <- time.Now()
	_, b, e = client.ReadMessage()
	liveAssert(t, e == nil && strings.Contains(string(b), `"reason":"revoked"`), string(b), e)
}
func TestLiveWebSocketTokenOnlySubprotocolAndRootGate(t *testing.T) {
	f, _, token := liveWSFixture(t)
	for _, tc := range []struct {
		path, protocol string
		status         int
	}{{"/ws/browser/tab/live?token=" + token, "", 401}, {"/ws/browser/tab/live", "otto-bearer, invalid", 401}} {
		r := httptest.NewRequest("GET", tc.path, nil)
		r.Header.Set("Connection", "upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Key", "key")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Protocol", tc.protocol)
		w := &livePipeWriter{ResponseRecorder: httptest.NewRecorder()}
		f.h.ServeHTTP(w, r)
		liveAssert(t, w.Code == tc.status, w.Code, w.Body.String())
	}
}
func TestLiveWebSocketSlowInputDoesNotBlockFramesAckOrBoundedQueue(t *testing.T) {
	f, s, token := liveWSFixture(t)
	release := make(chan struct{})
	s.viewer.hold = release
	client, _ := liveMemorySocket(t, f.h, "/ws/browser/tab/live", token)
	drive := []byte(`{"type":"text","text":"x"}`)
	liveAssert(t, client.WriteMessage(ws.TextMessage, drive) == nil)
	select {
	case m := <-s.viewer.in:
		liveAssert(t, m.Type == "text", m)
	case <-time.After(time.Second):
		t.Fatal("input worker not started")
	}
	s.viewer.out <- browserlive.ViewerOut{Frame: []byte{4, 5}}
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	kind, b, e := client.ReadMessage()
	liveAssert(t, e == nil && kind == ws.BinaryMessage && bytes.Equal(b, []byte{4, 5}), kind, b, e)
	for i := 0; i < 300; i++ {
		liveAssert(t, client.WriteMessage(ws.TextMessage, drive) == nil)
	}
	liveAssert(t, client.WriteMessage(ws.TextMessage, []byte(`{"type":"ack","seq":1}`)) == nil)
	select {
	case m := <-s.viewer.in:
		liveAssert(t, m.Type == "ack", m)
	case <-time.After(time.Second):
		t.Fatal("ack queued behind slow input")
	}
	close(release)
	for i := 0; i < 256; i++ {
		select {
		case m := <-s.viewer.in:
			liveAssert(t, m.Type == "text", m)
		case <-time.After(time.Second):
			t.Fatal("accepted input lost", i)
		}
	}
	select {
	case m := <-s.viewer.in:
		t.Fatal("input overflow was buffered", m)
	case <-time.After(25 * time.Millisecond):
	}
}
func TestLiveWebSocketActualMCPAndReadonlyAgentTokensRefused(t *testing.T) {
	f, _, _ := liveWSFixture(t)
	repo := auth.New(f.store)
	mcp, e := repo.IssueMCPToken(context.Background(), "root", nil)
	liveAssert(t, e == nil, e)
	_, e = f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json)VALUES('readonly','w','agent','shell','Fixture','idle','/outside','root','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"read_only":true}')`)
	liveAssert(t, e == nil, e)
	agent, _, e := repo.IssueSessionAPIToken(context.Background(), "root", "readonly")
	liveAssert(t, e == nil, e)
	for _, token := range []string{mcp, agent} {
		r := httptest.NewRequest("GET", "/ws/browser/tab/live", nil)
		r.Header.Set("Connection", "upgrade")
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Sec-WebSocket-Key", "key")
		r.Header.Set("Sec-WebSocket-Version", "13")
		r.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, "+token)
		w := &livePipeWriter{ResponseRecorder: httptest.NewRecorder()}
		f.h.ServeHTTP(w, r)
		liveAssert(t, w.Code == 403, w.Code, w.Body.String())
	}
}
func TestLiveWebSocketActualFrameBoundary(t *testing.T) {
	f, s, token := liveWSFixture(t)
	client, _ := liveMemorySocket(t, f.h, "/ws/browser/tab/live", token)
	prefix, suffix := `{"type":"ack","seq":1,"ignored":"`, `"}`
	payload := []byte(prefix + strings.Repeat("x", browserlive.MaxClientFrameBytes-len(prefix)-len(suffix)) + suffix)
	liveAssert(t, len(payload) == browserlive.MaxClientFrameBytes)
	liveAssert(t, client.WriteMessage(ws.TextMessage, payload) == nil)
	select {
	case m := <-s.viewer.in:
		liveAssert(t, m.Type == "ack", m)
	case <-time.After(time.Second):
		t.Fatal("exact-limit client message was refused")
	}
	writeDone := make(chan error, 1)
	go func() { writeDone <- client.WriteMessage(ws.TextMessage, append(payload, ' ')) }()
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	_, _, e := client.ReadMessage()
	liveAssert(t, e != nil, "oversized frame was accepted")
	select {
	case <-writeDone:
	case <-time.After(time.Second):
		t.Fatal("oversized writer was not released")
	}
}
