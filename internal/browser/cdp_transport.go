package browser

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	framews "otto/internal/websocket"
)

// cdpFrameConn exposes the HTTP upgrade response unchanged, then applies the
// source tungstenite frame bound to the same buffered stream. In particular,
// frame bytes prefetched with the upgrade headers cannot bypass the bound.
// Gorilla still owns HTTP upgrade and complete WebSocket protocol validation.
type cdpFrameConn struct {
	net.Conn
	buffered     *bufio.Reader
	frames       io.Reader
	headerSuffix uint32
	upgraded     bool
}

func newCDPFrameConn(c net.Conn) net.Conn {
	b := bufio.NewReader(c)
	return &cdpFrameConn{Conn: c, buffered: b, frames: framews.NewFrameLimitReader(b, 16<<20)}
}
func (c *cdpFrameConn) Read(dst []byte) (int, error) {
	if c.upgraded {
		return c.frames.Read(dst)
	}
	for i := range dst {
		b, e := c.buffered.ReadByte()
		if e != nil {
			return i, e
		}
		dst[i] = b
		c.headerSuffix = c.headerSuffix<<8 | uint32(b)
		if c.headerSuffix == 0x0d0a0d0a {
			c.upgraded = true
			return i + 1, nil
		}
	}
	return len(dst), nil
}
func dialCDPTransport(ctx context.Context, network, address string) (net.Conn, error) {
	c, e := (&net.Dialer{}).DialContext(ctx, network, address)
	if e != nil {
		return nil, e
	}
	return newCDPFrameConn(c), nil
}
func dialCDPTLSTransport(ctx context.Context, network, address string) (net.Conn, error) {
	// tls.Dialer uses the same system roots and address-derived ServerName as
	// Gorilla's default TLS path; framing begins only after TLS negotiation.
	c, e := (&tls.Dialer{}).DialContext(ctx, network, address)
	if e != nil {
		return nil, e
	}
	return newCDPFrameConn(c), nil
}
