package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fake struct {
	spawns, inits atomic.Int64
	mu            sync.Mutex
	docs          []string
}

func fakePool(t *testing.T, idle time.Duration) (*Pool, *fake) {
	t.Helper()
	f := &fake{}
	p, e := NewPool(context.Background(), PoolOptions{Idle: idle, Spawn: func(_ context.Context, _ PoolKey, _ string, _ []string) (ServerIO, error) {
		f.spawns.Add(1)
		a, b := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer b.Close()
			r := bufio.NewReader(b)
			for {
				body, e := ReadMessage(r)
				if e != nil {
					return
				}
				m := decode(t, body)
				method := str(m, "method")
				var reply any
				switch method {
				case "initialize":
					f.inits.Add(1)
					reply = map[string]any{"id": m["id"], "result": map[string]any{"capabilities": map[string]any{"hoverProvider": true}}}
				case "textDocument/hover":
					reply = map[string]any{"id": m["id"], "result": map[string]any{"contents": "hi"}}
				case "textDocument/didOpen", "textDocument/didClose":
					uri := docURI(m)
					f.mu.Lock()
					f.docs = append(f.docs, method+" "+uri)
					f.mu.Unlock()
					if method == "textDocument/didOpen" {
						reply = map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": uri, "diagnostics": []any{}}}
					}
				}
				if reply != nil {
					out, _ := json.Marshal(reply)
					if WriteMessage(b, out) != nil {
						return
					}
				}
			}
		}()
		return ServerIO{Reader: a, Writer: a, Close: func(ctx context.Context) error {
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
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if e := p.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return p, f
}
func recv(t *testing.T, a *Attached) map[string]json.RawMessage {
	t.Helper()
	select {
	case s, ok := <-a.Messages():
		if !ok {
			t.Fatal("attachment closed")
		}
		return decode(t, []byte(s))
	case <-time.After(2 * time.Second):
		t.Fatal("timed out")
	}
	return nil
}
func initClient(t *testing.T, a *Attached, id int) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"id": id, "method": "initialize", "params": map[string]any{"rootUri": "file:///r"}})
	if !a.Send(context.Background(), string(b)) {
		t.Fatal("send")
	}
	m := recv(t, a)
	var got int
	json.Unmarshal(m["id"], &got)
	if got != id {
		t.Fatal(m)
	}
	var result struct {
		Capabilities struct {
			HoverProvider bool `json:"hoverProvider"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(m["result"], &result) != nil || !result.Capabilities.HoverProvider {
		t.Fatal("source initialize hover capability lost", m)
	}
	if !a.Send(context.Background(), `{"method":"initialized"}`) {
		t.Fatal("initialized send")
	}
}
func TestSourcePoolSameOwnerLangRootSharesAndCollisionsRoute(t *testing.T) {
	p, f := fakePool(t, time.Minute)
	key := PoolKey{Owner: "u1", Lang: "typescript", Root: "/r"}
	a, e := p.Attach(context.Background(), key, "tsls", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := p.Attach(context.Background(), key, "tsls", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	if f.spawns.Load() != 1 || p.LiveServers() != 1 {
		t.Fatal("not shared")
	}
	initClient(t, a, 1)
	initClient(t, b, 1)
	if f.inits.Load() != 1 {
		t.Fatal("init twice")
	}
	hover := `{"id":7,"method":"textDocument/hover","params":{}}`
	if !b.Send(context.Background(), hover) || !a.Send(context.Background(), hover) {
		t.Fatal("source hover send failed")
	}
	for _, x := range []*Attached{b, a} {
		m := recv(t, x)
		if string(m["id"]) != "7" || string(m["result"]) != `{"contents":"hi"}` {
			t.Fatal(m)
		}
	}
	for _, a := range []*Attached{a, b} {
		select {
		case value, ok := <-a.Messages():
			t.Fatal("unexpected source socket message", value, ok)
		case <-time.After(100 * time.Millisecond):
		}
	}
	c, e := p.Attach(context.Background(), PoolKey{Owner: "u1", Lang: "typescript", Root: "/other"}, "tsls", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if f.spawns.Load() != 2 || p.LiveServers() != 2 {
		t.Fatal("root isolation")
	}
}
func TestSourcePoolDocumentsRefcountAndDiagnosticsRoute(t *testing.T) {
	p, f := fakePool(t, time.Minute)
	key := PoolKey{Owner: "u1", Lang: "typescript", Root: "/r"}
	a, _ := p.Attach(context.Background(), key, "tsls", nil)
	defer a.Close()
	b, _ := p.Attach(context.Background(), key, "tsls", nil)
	initClient(t, a, 1)
	initClient(t, b, 1)
	open := `{"method":"textDocument/didOpen","params":{"textDocument":{"uri":"file:///r/x.ts","text":"x"}}}`
	a.Send(context.Background(), open)
	m := recv(t, a)
	if str(object(m, "params"), "uri") != "file:///r/x.ts" {
		t.Fatal(m)
	}
	select {
	case <-b.Messages():
		t.Fatal("diagnostics leaked")
	case <-time.After(100 * time.Millisecond):
	}
	b.Send(context.Background(), open)
	recv(t, a)
	recv(t, b)
	a.Send(context.Background(), `{"method":"textDocument/didClose","params":{"textDocument":{"uri":"file:///r/x.ts"}}}`)
	b.Close()
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{"textDocument/didOpen file:///r/x.ts", "textDocument/didClose file:///r/x.ts", "textDocument/didOpen file:///r/x.ts", "textDocument/didClose file:///r/x.ts"}
	if len(f.docs) != len(want) {
		t.Fatal(f.docs)
	}
	for i := range want {
		if f.docs[i] != want[i] {
			t.Fatal(f.docs)
		}
	}
}
func TestSourcePoolIdleReuseThenReap(t *testing.T) {
	p, f := fakePool(t, 80*time.Millisecond)
	key := PoolKey{Owner: "u1", Lang: "typescript", Root: "/r"}
	a, _ := p.Attach(context.Background(), key, "tsls", nil)
	initClient(t, a, 1)
	a.Close()
	time.Sleep(20 * time.Millisecond)
	b, _ := p.Attach(context.Background(), key, "tsls", nil)
	initClient(t, b, 3)
	if f.spawns.Load() != 1 || f.inits.Load() != 1 {
		t.Fatal("warm server lost")
	}
	b.Close()
	time.Sleep(300 * time.Millisecond)
	if p.LiveServers() != 0 {
		t.Fatal("idle not reaped")
	}
	c, e := p.Attach(context.Background(), key, "tsls", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	initClient(t, c, 1)
	if f.spawns.Load() != 2 {
		t.Fatal(f.spawns.Load())
	}
}
func TestSourcePoolDifferentOwnersNeverShare(t *testing.T) {
	p, f := fakePool(t, time.Minute)
	var clients []*Attached
	for _, user := range []string{"alice", "bob", "alice"} {
		a, e := p.Attach(context.Background(), PoolKey{Owner: user, Lang: "typescript", Root: "/r"}, "tsls", nil)
		if e != nil {
			t.Fatal(e)
		}
		clients = append(clients, a)
	}
	for _, a := range clients {
		defer a.Close()
	}
	if f.spawns.Load() != 2 || p.LiveServers() != 2 {
		t.Fatal("cross-owner server shared")
	}
}
func TestSourcePoolStalledWriterBackpressuresSendsAndCloseJoins(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	p, e := NewPool(context.Background(), PoolOptions{WriteCap: 16 * 1024, Spawn: func(context.Context, PoolKey, string, []string) (ServerIO, error) {
		return ServerIO{Reader: a, Writer: a, Close: func(context.Context) error { return a.Close() }}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	defer p.Close(ctx)
	attached, e := p.Attach(ctx, PoolKey{Owner: "u", Lang: "go", Root: "/r"}, "gopls", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer attached.Close()
	body := strings.Repeat("x", 1024)
	accepted := 0
	blocked := false
	for i := 0; i < 3072; i++ {
		msg, _ := json.Marshal(map[string]any{"method": "textDocument/didChange", "params": map[string]any{"n": i, "text": body}})
		sendctx, done := context.WithTimeout(ctx, 200*time.Millisecond)
		ok := attached.Send(sendctx, string(msg))
		done()
		if !ok {
			blocked = true
			break
		}
		accepted++
	}
	if !blocked || accepted > 1088 {
		t.Fatal("unbounded writer backlog", accepted)
	}
	if e = p.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if attached.Send(ctx, `{}`) {
		t.Fatal("late send admitted")
	}
	_ = io.EOF
}
