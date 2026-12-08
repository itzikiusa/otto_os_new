package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/events"
)

func TestEventWirePingPongAndSilentPeerDeadline(t *testing.T) {
	_, _, server, handler := fixture(t)
	handler.timings.ping = 10 * time.Millisecond
	handler.timings.inbound = 35 * time.Millisecond
	c := dial(t, server)
	var pings int
	c.SetPingHandler(func(string) error { pings++; return nil })
	c.SetReadDeadline(time.Now().Add(time.Second))
	_, _, e := c.ReadMessage()
	if e == nil {
		t.Fatal("silent peer stayed open")
	}
	if pings < 2 {
		t.Fatalf("ping cadence absent: %d %v", pings, e)
	}
}
func TestEventWireControlAndBinaryFramesKeepPeerAlive(t *testing.T) {
	_, bus, server, handler := fixture(t)
	handler.timings.ping = 10 * time.Millisecond
	handler.timings.inbound = 35 * time.Millisecond
	c := dial(t, server)
	done := make(chan error, 1)
	go func() {
		c.SetReadDeadline(time.Now().Add(time.Second))
		_, raw, e := c.ReadMessage()
		if e == nil {
			var o map[string]any
			e = json.Unmarshal(raw, &o)
			if o["type"] != "notice" {
				e = errors.New("missing notice")
			}
		}
		done <- e
	}()
	// Default browser-like Pong handling and binary traffic each count inbound.
	for i := 0; i < 10; i++ {
		if e := c.WriteMessage(ws.BinaryMessage, []byte{0}); e != nil {
			t.Fatal(e)
		}
		time.Sleep(8 * time.Millisecond)
	}
	bus.Publish(events.Notice{Title: "alive"})
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
func TestEventWireRespondsToClientPing(t *testing.T) {
	_, bus, server, _ := fixture(t)
	c := dial(t, server)
	pong := false
	c.SetPongHandler(func(s string) error { pong = s == "probe"; return nil })
	if e := c.WriteControl(ws.PingMessage, []byte("probe"), time.Now().Add(time.Second)); e != nil {
		t.Fatal(e)
	}
	// Subscribe ack is ordered after the control frame on this connection.
	c.WriteMessage(ws.TextMessage, []byte(`{"type":"subscribe","topics":[]}`))
	readObject(t, c)
	if !pong {
		t.Fatal("client Ping received no matching Pong")
	}
	bus.Publish(events.Notice{})
}

type blockingOwners struct {
	entered, release chan struct{}
	once             sync.Once
}

func (o *blockingOwners) SessionOwner(ctx context.Context, _ string) (*string, error) {
	o.once.Do(func() { close(o.entered) })
	select {
	case <-o.release:
		owner := "person"
		return &owner, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func TestEventWireLagEmitsResync(t *testing.T) {
	_, bus, server, handler := fixture(t)
	owners := &blockingOwners{entered: make(chan struct{}), release: make(chan struct{})}
	handler.config.Owners = owners
	c := dial(t, server)
	// Ack ensures the subscription exists before publishing the first event.
	c.WriteMessage(ws.TextMessage, []byte(`{"type":"subscribe","topics":[]}`))
	readObject(t, c)
	bus.PublishStream(events.TranscriptLive{SessionID: "s", WorkspaceID: "w"})
	select {
	case <-owners.entered:
	case <-time.After(time.Second):
		t.Fatal("owner lookup absent")
	}
	for i := 0; i < events.DefaultCapacity+100; i++ {
		if e := bus.PublishStream(events.TranscriptLive{SessionID: "s", WorkspaceID: "w"}); e != nil {
			t.Fatal(e)
		}
	}
	close(owners.release)
	for i := 0; i < events.DefaultCapacity+5; i++ {
		o := readObject(t, c)
		if o["type"] == "resync" {
			if o["skipped"].(float64) <= 0 {
				t.Fatal(o)
			}
			return
		}
	}
	t.Fatal("lag was silent")
}

type fakeUIBridge struct {
	mu                     sync.Mutex
	registers, unregisters int
	last                   string
	frames                 chan string
	registered             chan struct{}
	removed                chan struct{}
}

func (b *fakeUIBridge) Register(context.Context, string) (UIConnection, error) {
	b.mu.Lock()
	b.registers++
	b.mu.Unlock()
	close(b.registered)
	return &fakeUIConnection{b}, nil
}

type fakeUIConnection struct{ bridge *fakeUIBridge }

func (c *fakeUIConnection) Frames() <-chan string { return c.bridge.frames }
func (c *fakeUIConnection) OnClientFrame(raw string) {
	c.bridge.mu.Lock()
	c.bridge.last = raw
	c.bridge.mu.Unlock()
	c.bridge.frames <- `{"type":"adapter_fixture"}`
}
func (c *fakeUIConnection) Unregister() {
	c.bridge.mu.Lock()
	c.bridge.unregisters++
	c.bridge.mu.Unlock()
	close(c.bridge.removed)
}
func TestEventHumanUIAdapterLifecycleAndAgentReceiveOnly(t *testing.T) {
	for _, agent := range []bool{false, true} {
		t.Run(map[bool]string{false: "human", true: "agent"}[agent], func(t *testing.T) {
			a, _, server, handler := fixture(t)
			bridge := &fakeUIBridge{frames: make(chan string, 1), registered: make(chan struct{}), removed: make(chan struct{})}
			handler.config.UIBridge = bridge
			if agent {
				sid := "agent"
				a.resolved.ManagedSessionID = &sid
			}
			c := dial(t, server)
			if !agent {
				select {
				case <-bridge.registered:
				case <-time.After(time.Second):
					t.Fatal("no UI registration")
				}
			}
			c.WriteMessage(ws.TextMessage, []byte(`{"type":"hello","client_id":"fixture"}`))
			c.WriteMessage(ws.TextMessage, []byte(`{"type":"subscribe","topics":[]}`))
			if agent {
				if o := readObject(t, c); o["type"] != "subscribe_ack" {
					t.Fatal(o)
				}
			} else {
				seen := map[string]bool{}
				for i := 0; i < 2; i++ {
					seen[readObject(t, c)["type"].(string)] = true
				}
				if !seen["adapter_fixture"] || !seen["subscribe_ack"] {
					t.Fatal(seen)
				}
			}
			c.Close()
			if !agent {
				select {
				case <-bridge.removed:
				case <-time.After(time.Second):
					t.Fatal("UI registration leaked")
				}
			}
			bridge.mu.Lock()
			defer bridge.mu.Unlock()
			if agent && bridge.registers != 0 {
				t.Fatal("agent registered as UI")
			}
		})
	}
}

// Keep the synthetic credential adapter checked against the real seam.
var _ Authenticator = (*fakeAuthenticator)(nil)
