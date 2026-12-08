package browser

import (
	"context"
	"encoding/binary"
	"errors"
	"github.com/gorilla/websocket"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type reviewCheckedContext struct {
	context.Context
	checked chan struct{}
	once    sync.Once
}

func (c *reviewCheckedContext) Err() error {
	err := c.Context.Err()
	c.once.Do(func() { close(c.checked) })
	return err
}

// Review regression: a canceled Rust async-mutex acquisition drops immediately;
// a Go request must not remain parked behind another request's sidecar startup.
// No engine success, parser, executable or child process is used here.
func TestReviewPhase3CanceledLeaseDoesNotWaitForUnrelatedInitialization(t *testing.T) {
	h, e := NewEngineHandle(handleOptions(t))
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	var starts atomic.Int32
	h.factory = func(context.Context) (*ownedBrowserService, error) {
		starts.Add(1)
		return nil, errors.New("must not start for canceled waiter")
	}
	h.mu.Lock()
	parent, cancel := context.WithCancel(context.Background())
	ctx := &reviewCheckedContext{Context: parent, checked: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		lease, e := h.lease(ctx)
		if lease != nil {
			lease.release()
		}
		done <- e
	}()
	<-ctx.checked
	cancel()
	select {
	case e := <-done:
		h.mu.Unlock()
		if !errors.Is(e, context.Canceled) {
			t.Fatal("lost cancellation", e)
		}
	case <-time.After(150 * time.Millisecond):
		h.mu.Unlock()
		<-done
		t.Fatalf("canceled lease stayed blocked on unrelated slot initialization; post-cancel factory calls=%d", starts.Load())
	}
	if starts.Load() != 0 {
		t.Fatal("canceled waiter started factory")
	}
}

// tungstenite validates UTF8 at the WebSocket transport boundary, unlike
// Gorilla's application-managed text validation. Invalid JSON text is a separate
// source case and remains ignored by the existing client tests.
func TestReviewPhase3InvalidUTF8CannotBecomeSuccessfulCDPReply(t *testing.T) {
	address := cdpPeer(t, func(c *websocket.Conn, m map[string]any) bool {
		_ = c.WriteMessage(websocket.TextMessage, []byte{0xff})
		_ = c.WriteJSON(map[string]any{"id": m["id"], "result": map[string]any{"ok": true}})
		return false
	})
	c, e := DialCDP(context.Background(), address)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, e = c.call(ctx, "Fixture.afterInvalidUTF8", map[string]any{}, ""); e == nil {
		t.Fatal("invalid UTF8 text was ignored and later CDP reply succeeded")
	}
}

// Pinned tungstenite0.29 defaults cap each frame at16MiB independently of its
// 64MiB message cap. A declaration alone must fail, without waiting for payload.
func TestReviewPhase3CDPFrameLimitRejectsHeaderBeforePayload(t *testing.T) {
	sent := make(chan struct{})
	release := make(chan struct{})
	address := cdpPeer(t, func(c *websocket.Conn, m map[string]any) bool {
		var frame [10]byte
		frame[0] = 0x81
		frame[1] = 127
		binary.BigEndian.PutUint64(frame[2:], (16<<20)+1)
		_, _ = c.UnderlyingConn().Write(frame[:])
		close(sent)
		<-release
		return false
	})
	c, e := DialCDP(context.Background(), address)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	callDone := make(chan struct{})
	go func() { _, _ = c.call(ctx, "Fixture.oversizedFrame", map[string]any{}, ""); close(callDone) }()
	<-sent
	eventCtx, stop := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer stop()
	_, e = c.nextEvent(eventCtx)
	close(release)
	cancel()
	<-callDone
	var ce *CDPError
	if !errors.As(e, &ce) || ce.Kind != CDPClosed {
		t.Fatal("declared oversized frame did not close transport before payload", e)
	}
}
