package uibridge

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
	"otto/internal/websocket"
	"strings"
	"testing"
	"time"
)

var _ websocket.UIBridge = (*Bridge)(nil)

func fixtureBridge(t *testing.T) *Bridge {
	t.Helper()
	b, e := New(Options{BootID: "actual-fixture-boot", BootRestore: func() *BootRestore { return &BootRestore{KeptRunning: 2, Suspended: 1} }})
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func frame(t *testing.T, c websocket.UIConnection) *orderedjson.Object {
	t.Helper()
	select {
	case raw := <-c.Frames():
		v, e := orderedjson.Decode([]byte(raw))
		if e != nil {
			t.Fatal(e)
		}
		return v.(*orderedjson.Object)
	case <-time.After(2 * time.Second):
		t.Fatal("missing UI frame")
		return nil
	}
}
func helloConn(t *testing.T, b *Bridge) (websocket.UIConnection, string) {
	t.Helper()
	c, e := b.Register(context.Background(), "u")
	if e != nil {
		t.Fatal(e)
	}
	c.OnClientFrame(`{"type":"hello","client_id":"dev","window_id":"w","pane":"main","module":"connections","capabilities":["open","db_run_query"]}`)
	ack := frame(t, c)
	id, _ := ack.Get("conn_id")
	return c, id.(string)
}
func session() sessionmodel.Session {
	return sessionmodel.Session{ID: "s1", WorkspaceID: "ws", CreatedBy: "u", Title: "Fix the report", Provider: "claude"}
}
func assertKind(t *testing.T, e error, want core.Kind) {
	t.Helper()
	var v core.Error
	if !errors.As(e, &v) || v.Kind != want {
		t.Fatalf("kind %v want%d", e, want)
	}
}
func TestSourceRegistryHelloPresenceUnregister(t *testing.T) {
	for _, opts := range []Options{{}, {BootID: "boot"}, {BootRestore: func() *BootRestore { return nil }}} {
		if _, e := New(opts); e == nil {
			t.Fatal("required typed boot facts absent")
		}
	}
	b := fixtureBridge(t)
	c, e := b.Register(context.Background(), "u")
	if e != nil {
		t.Fatal(e)
	}
	defer c.Unregister()
	if len(b.Docs()) != 0 || b.UserHasDocs("u") {
		t.Fatal("target before hello")
	}
	c.OnClientFrame(`{"type":"presence","module":"git"}`)
	if len(b.Docs()) != 0 {
		t.Fatal("presence creates document")
	}
	c.OnClientFrame(`{"type":"hello","client_id":"dev","window_id":"w","pane":"side","host_window_id":"host","module":"connections","capabilities":["open","open"]}`)
	ack := frame(t, c)
	id, _ := ack.Get("conn_id")
	boot, _ := ack.Get("boot_id")
	restore, _ := ack.Get("boot_restore")
	n, _ := restore.(*orderedjson.Object).Get("kept_running")
	if boot != "actual-fixture-boot" || n != json.Number("2") {
		t.Fatal("real snapshot not sent")
	}
	if id == "" || len(b.Docs()) != 1 || !b.UserHasDocs("u") {
		t.Fatal("registration")
	}
	docs := b.Docs()
	docs[0].Capabilities["poison"] = true
	*docs[0].HostWindowID = "poison"
	if b.Docs()[0].Capabilities["poison"] || *b.Docs()[0].HostWindowID != "host" {
		t.Fatal("snapshot alias")
	}
	c.OnClientFrame(`{"type":"presence","route":"git","module":"git","visible":true}`)
	if d := b.Docs()[0]; d.Module != "git" || !d.Visible || d.Focused {
		t.Fatal(d)
	}
	c.Unregister()
	if len(b.Docs()) != 0 || b.UserHasDocs("u") {
		t.Fatal("not removed")
	}
	c.Unregister()
	c.OnClientFrame(`{"type":"hello","client_id":"x","window_id":"x","pane":"main"}`)
}
func TestSourcePendingRoundTripAndReplyAuthority(t *testing.T) {
	b := fixtureBridge(t)
	c, conn := helloConn(t, b)
	defer c.Unregister()
	id, rx, e := b.sendCommand(conn, session(), "db_run_query", val(t, `{"tab_id":"t"}`), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	f := frame(t, c)
	if kind, _ := f.Get("type"); kind != "ui_command" {
		t.Fatal(kind)
	}
	if got, _ := f.Get("id"); got != id {
		t.Fatal(got)
	}
	if got, _ := f.Get("deadline_ms"); got != json.Number("1000") {
		t.Fatal(got)
	}
	agent, _ := f.Get("agent")
	title, _ := agent.(*orderedjson.Object).Get("title")
	if title != "Fix the report" {
		t.Fatal(title)
	}
	reply := Reply{OK: true, Result: val(t, `{"rows":[[1]]}`)}
	assertKind(t, b.Complete(id, "mallory", &conn, reply), core.Forbidden)
	other := "other"
	assertKind(t, b.Complete(id, "u", &other, reply), core.Forbidden)
	assertKind(t, b.Complete(id, "u", nil, reply), core.Forbidden)
	assertKind(t, b.Progress(id, "mallory", &conn, "x", true), core.Forbidden)
	if e := b.Complete(id, "u", &conn, reply); e != nil {
		t.Fatal(e)
	}
	got, e := b.awaitOutcome(context.Background(), id, rx)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := orderedjson.Marshal(got)
	if string(raw) != `{"rows":[[1]]}` {
		t.Fatal(string(raw))
	}
	assertKind(t, b.Complete(id, "u", &conn, reply), core.NotFound)
}
func TestSourcePendingCancellationTimeoutProgressAndClose(t *testing.T) {
	for _, mode := range []string{"timeout", "caller_gone", "revoked", "closed", "error"} {
		t.Run(mode, func(t *testing.T) {
			b := fixtureBridge(t)
			c, conn := helloConn(t, b)
			defer c.Unregister()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			budget := time.Second
			if mode == "timeout" {
				budget = 20 * time.Millisecond
			}
			id, rx, e := b.sendCommand(conn, session(), "db_run_query", val(t, `{}`), budget)
			if e != nil {
				t.Fatal(e)
			}
			_ = frame(t, c)
			if e := b.Progress(id, "u", &conn, "last useful progress", false); e != nil {
				t.Fatal(e)
			}
			switch mode {
			case "caller_gone":
				cancel()
			case "revoked":
				b.CancelSession("s1", "revoked", UIError{Code: "cancelled_by_user", Message: "stopped"})
			case "closed":
				c.Unregister()
			case "error":
				if e := b.Complete(id, "u", &conn, Reply{Error: &ReplyError{Code: "boom", Message: strings.Repeat("😀", 2100)}}); e != nil {
					t.Fatal(e)
				}
			}
			_, e = b.awaitOutcome(ctx, id, rx)
			if e == nil {
				t.Fatal("failure lost")
			}
			if mode == "caller_gone" {
				if !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
			} else {
				var ui UIError
				if !errors.As(e, &ui) {
					t.Fatal(e)
				}
				switch mode {
				case "timeout":
					if ui.Code != "timeout" || !strings.Contains(ui.Message, "last useful progress") {
						t.Fatal(ui)
					}
				case "revoked":
					if ui.Code != "cancelled_by_user" {
						t.Fatal(ui)
					}
				case "closed":
					if ui.Code != "no_ui_client" {
						t.Fatal(ui)
					}
				case "error":
					if ui.Code != "failed" || len([]rune(ui.Message)) != 2000 {
						t.Fatal("error normalization")
					}
				}
			}
			if mode == "timeout" || mode == "caller_gone" || mode == "revoked" {
				cancelFrame := frame(t, c)
				if kind, _ := cancelFrame.Get("type"); kind != "ui_command_cancel" {
					t.Fatal(kind)
				}
				if reason, _ := cancelFrame.Get("reason"); reason != mode && !(mode == "revoked" && reason == "revoked") {
					t.Fatal(reason)
				}
			}
			assertKind(t, b.Progress(id, "u", &conn, "late", true), core.NotFound)
		})
	}
}
func TestSourceAwaitingHumanAndQueueSaturation(t *testing.T) {
	b := fixtureBridge(t)
	c, conn := helloConn(t, b)
	defer c.Unregister()
	id, rx, e := b.sendCommand(conn, session(), "db_run_query", val(t, `{}`), 20*time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	_ = frame(t, c)
	if e := b.Progress(id, "u", &conn, strings.Repeat("😀", 600), true); e != nil {
		t.Fatal(e)
	}
	time.Sleep(30 * time.Millisecond)
	if e := b.Complete(id, "u", &conn, Reply{OK: true}); e != nil {
		t.Fatal(e)
	}
	v, e := b.awaitOutcome(context.Background(), id, rx)
	if e != nil || v != nil {
		t.Fatal(v, e)
	}
	for i := 0; i < 64; i++ {
		if _, _, e := b.sendCommand(conn, session(), "db_run_query", nil, time.Second); e != nil {
			t.Fatalf("queue%d %v", i, e)
		}
	}
	if _, _, e := b.sendCommand(conn, session(), "db_run_query", nil, time.Second); e == nil {
		t.Fatal("saturated queue fake success")
	}
	c.Unregister()
	if !b.ShouldRequest("s") || b.ShouldRequest("s") || !b.ShouldRequest("other") {
		t.Fatal("session request gate")
	}
}

func TestRegistryResultOwnsSourceValueAndPendingCleanup(t *testing.T) {
	b := fixtureBridge(t)
	c, conn := helloConn(t, b)
	defer c.Unregister()
	id, rx, e := b.sendCommand(conn, session(), "state", nil, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	_ = frame(t, c)
	result := val(t, `{"nested":{"field":"original"}}`).(*orderedjson.Object)
	if e := b.Complete(id, "u", &conn, Reply{OK: true, Result: result}); e != nil {
		t.Fatal(e)
	}
	nested, _ := result.Get("nested")
	nested.(*orderedjson.Object).Set("field", "mutated")
	got, e := b.awaitOutcome(context.Background(), id, rx)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := orderedjson.Marshal(got)
	if string(raw) != `{"nested":{"field":"original"}}` {
		t.Fatalf("result ownership escaped: %s", raw)
	}
	b.mu.Lock()
	left := len(b.pending)
	b.mu.Unlock()
	if left != 0 {
		t.Fatalf("pending commands leaked %d", left)
	}
}
