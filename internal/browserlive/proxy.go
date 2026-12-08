package browserlive

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"otto/internal/netguard"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const ProxyMaxConnections = 128
const ProxyHandshakeTimeout = 10 * time.Second
const ProxyConnectTimeout = 15 * time.Second

type ProxyTarget struct {
	IP     netip.Addr
	Domain string
	Port   uint16
}
type ProxyDial func(context.Context, string, string) (net.Conn, error)

// VetProxyTarget returns pinned numeric destinations. A domain field carrying
// an IP literal is classified by HandshakeProxy before it reaches this point.
func VetProxyTarget(ctx context.Context, guard *netguard.Guard, target ProxyTarget) ([]netip.AddrPort, error) {
	if target.IP.IsValid() {
		if netguard.IsBlockedIP(target.IP) {
			return nil, fmt.Errorf("blocked address %s", target.IP)
		}
		return []netip.AddrPort{netip.AddrPortFrom(target.IP, target.Port)}, nil
	}
	return guard.ResolveHostChecked(ctx, target.Domain, target.Port)
}

func HandshakeProxy(stream io.ReadWriter) (ProxyTarget, error) {
	var target ProxyTarget
	var head [2]byte
	if _, e := io.ReadFull(stream, head[:]); e != nil {
		return target, e
	}
	if head[0] != 5 {
		return target, errors.New("not socks5")
	}
	methods := make([]byte, int(head[1]))
	if _, e := io.ReadFull(stream, methods); e != nil {
		return target, e
	}
	none := false
	for _, method := range methods {
		none = none || method == 0
	}
	if !none {
		if e := writeProxyBytes(stream, []byte{5, 255}); e != nil {
			return target, e
		}
		return target, errors.New("no acceptable auth method")
	}
	if e := writeProxyBytes(stream, []byte{5, 0}); e != nil {
		return target, e
	}
	var domainBytes []byte
	var domainField bool
	var request [4]byte
	if _, e := io.ReadFull(stream, request[:]); e != nil {
		return target, e
	}
	if request[0] != 5 {
		return target, errors.New("bad request version")
	}
	if request[1] != 1 {
		if e := proxyReply(stream, 7); e != nil {
			return target, e
		}
		return target, errors.New("only CONNECT is supported")
	}
	switch request[3] {
	case 1:
		var b [4]byte
		if _, e := io.ReadFull(stream, b[:]); e != nil {
			return target, e
		}
		target.IP = netip.AddrFrom4(b)
	case 4:
		var b [16]byte
		if _, e := io.ReadFull(stream, b[:]); e != nil {
			return target, e
		}
		target.IP = netip.AddrFrom16(b)
	case 3:
		var n [1]byte
		if _, e := io.ReadFull(stream, n[:]); e != nil {
			return target, e
		}
		name := make([]byte, int(n[0]))
		if _, e := io.ReadFull(stream, name); e != nil {
			return target, e
		}
		domainBytes = name
		domainField = true
	default:
		if e := proxyReply(stream, 8); e != nil {
			return target, e
		}
		return target, errors.New("unsupported address type")
	}
	var port [2]byte
	if _, e := io.ReadFull(stream, port[:]); e != nil {
		return target, e
	}
	target.Port = binary.BigEndian.Uint16(port[:])
	if domainField {
		if !utf8.Valid(domainBytes) {
			return target, errors.New("non-utf8 host")
		}
		target.Domain = string(domainBytes)
		if ip, e := netip.ParseAddr(strings.Trim(target.Domain, "[]")); e == nil && ip.Zone() == "" {
			target.IP = ip
			target.Domain = ""
		}
	}
	return target, nil
}
func writeProxyBytes(writer io.Writer, bytes []byte) error {
	for len(bytes) > 0 {
		n, e := writer.Write(bytes)
		if e != nil {
			return e
		}
		if n <= 0 || n > len(bytes) {
			return io.ErrShortWrite
		}
		bytes = bytes[n:]
	}
	return nil
}
func proxyReply(writer io.Writer, code byte) error {
	return writeProxyBytes(writer, []byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
}

type ownedProxyConn struct {
	net.Conn
	once sync.Once
}

func (c *ownedProxyConn) Close() error {
	var err error
	c.once.Do(func() { err = c.Conn.Close() })
	return err
}

// GuardProxy owns the listener, every accepted connection and every upstream
// connection. Close joins its complete task tree, including in-flight handshakes.
type GuardProxy struct {
	listener    net.Listener
	guard       *netguard.Guard
	dial        ProxyDial
	port        uint16
	ctx         context.Context
	cancel      context.CancelFunc
	stopParent  func() bool
	mu          sync.Mutex
	closing     bool
	active      int
	connections map[*ownedProxyConn]struct{}
	wg          sync.WaitGroup
	done        chan struct{}
}

// StartGuardProxy binds only on explicit runtime use; construction of settings
// or the daemon's ordinary reader browser does not call this function.
func StartGuardProxy(ctx context.Context, guard *netguard.Guard) (*GuardProxy, error) {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	proxy, e := StartGuardProxyWithIO(ctx, guard, listener, nil)
	if e != nil {
		listener.Close()
	}
	return proxy, e
}
func StartGuardProxyWithIO(ctx context.Context, guard *netguard.Guard, listener net.Listener, dial ProxyDial) (*GuardProxy, error) {
	if listener == nil {
		return nil, errors.New("nil proxy listener")
	}
	host, portText, e := net.SplitHostPort(listener.Addr().String())
	if e != nil {
		return nil, e
	}
	ip, e := netip.ParseAddr(host)
	if e != nil || !ip.IsLoopback() {
		return nil, errors.New("proxy listener must be loopback")
	}
	port, e := strconv.ParseUint(portText, 10, 16)
	if e != nil {
		return nil, e
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	ownedCtx, cancel := context.WithCancel(ctx)
	proxy := &GuardProxy{listener: listener, guard: guard, dial: dial, port: uint16(port), ctx: ownedCtx, cancel: cancel, connections: make(map[*ownedProxyConn]struct{}), done: make(chan struct{})}
	proxy.wg.Add(1)
	go proxy.acceptLoop()
	proxy.stopParent = context.AfterFunc(ctx, proxy.shutdown)
	go func() { proxy.wg.Wait(); close(proxy.done) }()
	return proxy, nil
}
func (p *GuardProxy) Port() uint16 { return p.port }
func (p *GuardProxy) ChromeArgs() []string {
	return []string{fmt.Sprintf("--proxy-server=socks5://127.0.0.1:%d", p.port), "--proxy-bypass-list=<-loopback>"}
}
func (p *GuardProxy) Closed() <-chan struct{} { return p.done }
func (p *GuardProxy) Close(ctx context.Context) error {
	if p.stopParent != nil {
		p.stopParent()
	}
	p.shutdown()
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *GuardProxy) shutdown() {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return
	}
	p.closing = true
	p.cancel()
	all := make([]*ownedProxyConn, 0, len(p.connections))
	for connection := range p.connections {
		all = append(all, connection)
	}
	p.mu.Unlock()
	p.listener.Close()
	for _, connection := range all {
		connection.Close()
	}
}
func proxyPeerLoopback(address net.Addr) bool {
	host, _, e := net.SplitHostPort(address.String())
	if e != nil {
		return false
	}
	ip, e := netip.ParseAddr(host)
	return e == nil && ip.IsLoopback()
}
func (p *GuardProxy) acceptLoop() {
	defer p.wg.Done()
	for {
		connection, e := p.listener.Accept()
		if e != nil {
			select {
			case <-p.ctx.Done():
				return
			case <-time.After(50 * time.Millisecond):
				continue
			}
		}
		p.mu.Lock()
		if p.closing || !proxyPeerLoopback(connection.RemoteAddr()) || p.active >= ProxyMaxConnections {
			p.mu.Unlock()
			connection.Close()
			continue
		}
		owned := &ownedProxyConn{Conn: connection}
		p.connections[owned] = struct{}{}
		p.active++
		p.wg.Add(1)
		p.mu.Unlock()
		go func() {
			defer p.wg.Done()
			defer func() { owned.Close(); p.mu.Lock(); delete(p.connections, owned); p.active--; p.mu.Unlock() }()
			p.serve(owned)
		}()
	}
}
func (p *GuardProxy) ownUpstream(connection net.Conn) *ownedProxyConn {
	owned := &ownedProxyConn{Conn: connection}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing {
		owned.Close()
		return nil
	}
	p.connections[owned] = struct{}{}
	return owned
}
func (p *GuardProxy) releaseUpstream(connection *ownedProxyConn) {
	connection.Close()
	p.mu.Lock()
	delete(p.connections, connection)
	p.mu.Unlock()
}
func setProxyNoDelay(connection net.Conn) {
	if tcp, ok := connection.(interface{ SetNoDelay(bool) error }); ok {
		_ = tcp.SetNoDelay(true)
	}
}
func (p *GuardProxy) serve(client *ownedProxyConn) {
	setProxyNoDelay(client.Conn)
	_ = client.SetDeadline(time.Now().Add(ProxyHandshakeTimeout))
	target, e := HandshakeProxy(client)
	if e != nil {
		return
	}
	_ = client.SetDeadline(time.Time{})
	vetCtx, cancel := context.WithTimeout(p.ctx, ProxyConnectTimeout)
	destinations, e := VetProxyTarget(vetCtx, p.guard, target)
	cancel()
	if e != nil {
		_ = proxyReply(client, 2)
		return
	}
	var upstream *ownedProxyConn
	for _, destination := range destinations {
		dialCtx, cancel := context.WithTimeout(p.ctx, ProxyConnectTimeout)
		connection, e := p.dial(dialCtx, "tcp", destination.String())
		cancel()
		if e == nil && connection != nil {
			upstream = p.ownUpstream(connection)
			break
		}
	}
	if upstream == nil {
		_ = proxyReply(client, 4)
		return
	}
	defer p.releaseUpstream(upstream)
	setProxyNoDelay(upstream.Conn)
	if e = proxyReply(client, 0); e != nil {
		return
	}
	results := make(chan error, 2)
	copyDirection := func(destination, source *ownedProxyConn) {
		_, err := io.Copy(destination, source)
		if err != nil {
			destination.Close()
			source.Close()
		} else if writer, ok := destination.Conn.(interface{ CloseWrite() error }); ok {
			_ = writer.CloseWrite()
		} else {
			destination.Close()
		}
		results <- err
	}
	go copyDirection(upstream, client)
	go copyDirection(client, upstream)
	<-results
	<-results
}
