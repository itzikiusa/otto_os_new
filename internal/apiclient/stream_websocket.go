package apiclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	ws "github.com/gorilla/websocket"
	"net"
	"net/netip"
	"otto/internal/dbdrivers/tlsroots"
	"strconv"
	"strings"
)

const streamWebSocketUnsupported = "WebSocket supports GET headers, query and auth; TLS verification must be enabled, SSH and request bodies are unavailable"

func (e *Executor) PrepareWebSocket(ctx context.Context, wid string, actor Actor, in ExecuteRequest) (*PreparedStream, error) {
	if in.VerifySSL != nil && !*in.VerifySSL || in.SSHConnectionID != nil || in.Body != "" || strings.ToUpper(in.Method) != "GET" {
		return nil, errors.New(streamWebSocketUnsupported)
	}
	return e.PrepareStream(ctx, wid, actor, in)
}

// Dial once to vetted addresses; Gorilla's default proxy/DNS path is disabled.
// Source WebSocket uses prepared explicit headers, not the reqwest cookie jar.
func (p *PreparedStream) OpenWebSocket() (*ws.Conn, error) {
	ctx, cancel := context.WithTimeout(p.ctx, p.timeout)
	defer cancel()
	u := p.request.URL
	if len(u.String()) > 65534 {
		return nil, errors.New("HTTP format error: uri too long")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return nil, fmt.Errorf("blocked url scheme: %s", u.Scheme)
	}
	port := uint16(80)
	if scheme == "wss" {
		port = 443
	}
	if s := u.Port(); s != "" {
		n, err := strconv.ParseUint(s, 10, 16)
		if err != nil {
			return nil, err
		}
		port = uint16(n)
	}
	var addrs []netip.AddrPort
	if p.local {
		if err := precheckStreamAllowLocal(u.String(), true); err != nil {
			return nil, errors.New(p.Scrub(err.Error()))
		}
		host := u.Hostname()
		if ip, err := netip.ParseAddr(host); err == nil {
			if err := checkAllowLocalStreamAddr(host, ip, port); err != nil {
				return nil, errors.New(p.Scrub(err.Error()))
			}
			addrs = []netip.AddrPort{netip.AddrPortFrom(ip, port)}
		} else {
			var ips []netip.Addr
			var err error
			if p.executor.guard != nil && p.executor.guard.Resolver != nil {
				ips, err = p.executor.guard.Resolver.LookupNetIP(ctx, "ip", host)
			} else {
				ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			}
			if err != nil {
				return nil, errors.New(p.Scrub(fmt.Sprintf("dns resolution failed for %s: %v", host, err)))
			}
			if len(ips) == 0 {
				return nil, errors.New(p.Scrub(fmt.Sprintf("host %s did not resolve", host)))
			}
			for _, ip := range ips {
				if err := checkAllowLocalStreamAddr(host, ip, port); err != nil {
					return nil, errors.New(p.Scrub(err.Error()))
				}
				addrs = append(addrs, netip.AddrPortFrom(ip, port))
			}
		}
	} else {
		var err error
		addrs, err = p.executor.guard.ResolveHostChecked(ctx, u.Hostname(), port)
		if err != nil {
			return nil, errors.New(p.Scrub(err.Error()))
		}
	}
	var stopHandshake func()
	handshakeContext := ctx
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		var last error
		for _, a := range addrs {
			c, err := (&net.Dialer{}).DialContext(ctx, "tcp", a.String())
			if err == nil {
				joined := make(chan struct{})
				stop := context.AfterFunc(handshakeContext, func() { defer close(joined); c.Close() })
				stopHandshake = func() {
					if !stop() {
						<-joined
					}
				}
				return c, nil
			}
			last = err
		}
		if last == nil {
			last = errors.New("no addresses")
		}
		return nil, last
	}
	d := ws.Dialer{Proxy: nil, HandshakeTimeout: p.timeout, NetDialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		c, err := dial(ctx, n, a)
		if err != nil {
			return nil, err
		}
		return newStreamHandshakeConn(c, p.request), nil
	}, NetDialTLSContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		c, err := dial(ctx, n, a)
		if err != nil {
			return nil, err
		}
		cfg, err := streamTLSConfig(u.Hostname())
		if err != nil {
			c.Close()
			return nil, err
		}
		t := tls.Client(c, cfg)
		if err = t.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, err
		}
		return newStreamHandshakeConn(t, p.request), nil
	}}
	c, resp, err := d.DialContext(ctx, u.String(), nil)
	if stopHandshake != nil {
		stopHandshake()
	}
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		if ctx.Err() != nil && p.ctx.Err() == nil {
			return nil, errors.New("WebSocket connection timed out")
		}
		return nil, errors.New("WebSocket handshake failed; check the server URL, TLS certificate and authorization")
	}
	c.SetReadLimit(1 << 20)
	// Join this callback when the owner closes the socket; a completed handshake
	// must remain cancellable through executor/adapter shutdown.
	joined := make(chan struct{})
	stop := context.AfterFunc(p.ctx, func() { defer close(joined); c.Close() })
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		if !stop() {
			<-joined
		}
		c.Close()
		return nil, context.Canceled
	}
	old := p.done
	p.done = func() {
		if !stop() {
			<-joined
		}
		c.Close()
		old()
	}
	p.closeMu.Unlock()
	return c, nil
}

// Source tokio-tungstenite is built with rustls-tls-webpki-roots, not native roots.
func streamTLSConfig(host string) (*tls.Config, error) {
	roots, err := tlsroots.Pool(nil)
	if err != nil {
		return nil, err
	}
	return &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS12}, nil
}
