package browser

import (
	"bytes"
	"context"
	"encoding/binary"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"testing"
	"time"
)

func TestCDPFrameGuardPreservesUpgradePrefetch(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	raw := []byte("HTTP/1.1 101 Switching Protocols\r\nX-Fixture: yes\r\n\r\n")
	header := binary.BigEndian.AppendUint64([]byte{0x81, 127}, (16<<20)+1)
	go func() { _, _ = b.Write(append(raw, header...)) }()
	guarded := newCDPFrameConn(a)
	got := make([]byte, len(raw))
	if _, e := io.ReadFull(guarded, got); e != nil || !bytes.Equal(got, raw) {
		t.Fatal("upgrade changed", e)
	}
	_ = a.SetReadDeadline(time.Now().Add(time.Second))
	if _, e := guarded.Read(make([]byte, 1)); e == nil {
		t.Fatal("prefetched oversized frame accepted")
	}
}

func TestCDPFragmentedMessageAboveFrameLimitRemainsAccepted(t *testing.T) {
	addr := cdpPeer(t, func(c *websocket.Conn, _ map[string]any) bool {
		payload := append([]byte(`{"method":"Fixture.fragmented","params":{}}`), bytes.Repeat([]byte{' '}, 17<<20)...)
		for start := 0; start < len(payload); {
			end := min(start+(8<<20), len(payload))
			op := byte(0)
			if start == 0 {
				op = 1
			}
			if end == len(payload) {
				op |= 0x80
			}
			h := binary.BigEndian.AppendUint64([]byte{op, 127}, uint64(end-start))
			if _, e := c.UnderlyingConn().Write(h); e != nil {
				return false
			}
			if _, e := c.UnderlyingConn().Write(payload[start:end]); e != nil {
				return false
			}
			start = end
		}
		return true
	})
	c, e := DialCDP(context.Background(), addr)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Queue a request to trigger the private peer without waiting for its reply.
	go func() { _, _ = c.call(ctx, "Fixture.fragmented", map[string]any{}, "") }()
	event, e := c.nextEvent(ctx)
	if e != nil || event.method != "Fixture.fragmented" {
		t.Fatal(event, e)
	}
}
