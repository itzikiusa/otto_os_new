package browserlive

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"otto/internal/netguard"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type proxyBuffer struct {
	*bytes.Reader
	out bytes.Buffer
}

func (b *proxyBuffer) Write(p []byte) (int, error) { return b.out.Write(p) }
func handshakeFixture(b []byte) (ProxyTarget, []byte, error) {
	r := &proxyBuffer{Reader: bytes.NewReader(b)}
	target, e := HandshakeProxy(r)
	return target, r.out.Bytes(), e
}
func requestIP(ip string, port uint16) []byte {
	a := netip.MustParseAddr(ip)
	request := []byte{5, 1, 0, 5, 1, 0}
	if a.Is4() {
		request = append(request, 1)
		v := a.As4()
		request = append(request, v[:]...)
	} else {
		request = append(request, 4)
		v := a.As16()
		request = append(request, v[:]...)
	}
	return binary.BigEndian.AppendUint16(request, port)
}
func requestDomain(host string, port uint16) []byte {
	b := append([]byte{5, 1, 0, 5, 1, 0, 3, byte(len(host))}, []byte(host)...)
	return binary.BigEndian.AppendUint16(b, port)
}
func TestProxySourceDomainAndIPHandshake(t *testing.T) {
	target, answered, e := handshakeFixture(requestDomain("example.com", 443))
	if e != nil || target.Domain != "example.com" || target.Port != 443 || target.IP.IsValid() {
		t.Fatal(target, e)
	}
	if !bytes.Equal(answered, []byte{5, 0}) {
		t.Fatal(answered)
	}
	target, _, e = handshakeFixture(requestIP("127.0.0.1", 80))
	if e != nil || target.IP != netip.MustParseAddr("127.0.0.1") || target.Port != 80 {
		t.Fatal(target, e)
	}
	target, _, e = handshakeFixture(requestDomain("169.254.169.254", 80))
	if e != nil || !target.IP.IsValid() || target.Port != 80 {
		t.Fatal(target, e)
	}
}
func TestProxySourceUnsupportedAndAuth(t *testing.T) {
	for _, command := range []byte{2, 3} {
		b := requestIP("1.1.1.1", 80)
		b[4] = command
		_, answer, e := handshakeFixture(b)
		if e == nil || !bytes.Equal(answer[2:4], []byte{5, 7}) {
			t.Fatal(answer, e)
		}
	}
	_, answer, e := handshakeFixture([]byte{5, 1, 2})
	if e == nil || !bytes.Equal(answer, []byte{5, 255}) {
		t.Fatal(answer, e)
	}
}
func TestProxySourceVetting(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "10.1.2.3", "::1"} {
		if _, e := VetProxyTarget(context.Background(), nil, ProxyTarget{IP: netip.MustParseAddr(ip), Port: 443}); e == nil {
			t.Fatal(ip)
		}
	}
	if _, e := VetProxyTarget(context.Background(), &netguard.Guard{Resolver: proxyFixtureResolver{addresses: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}}, ProxyTarget{Domain: "localhost", Port: 7700}); e == nil {
		t.Fatal("localhost")
	}
	if _, e := VetProxyTarget(context.Background(), nil, ProxyTarget{IP: netip.MustParseAddr("8.8.8.8"), Port: 443}); e != nil {
		t.Fatal(e)
	}
}

type memoryProxyListener struct {
	accepted chan net.Conn
	done     chan struct{}
	once     sync.Once
}

func newMemoryProxyListener() *memoryProxyListener {
	return &memoryProxyListener{accepted: make(chan net.Conn), done: make(chan struct{})}
}
func (l *memoryProxyListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.accepted:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *memoryProxyListener) Close() error { l.once.Do(func() { close(l.done) }); return nil }
func (l *memoryProxyListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}
}

type proxyMemoryConn struct {
	net.Conn
	remote net.Addr
}

func (c proxyMemoryConn) RemoteAddr() net.Addr { return c.remote }
func (l *memoryProxyListener) connect(t *testing.T) net.Conn {
	t.Helper()
	client, server := net.Pipe()
	select {
	case l.accepted <- proxyMemoryConn{Conn: server, remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 333}}:
	case <-l.done:
		t.Fatal("listener closed")
	}
	t.Cleanup(func() { client.Close() })
	return client
}
func fixtureProxy(t *testing.T, dial ProxyDial) (*GuardProxy, *memoryProxyListener) {
	t.Helper()
	listener := newMemoryProxyListener()
	proxy, e := StartGuardProxyWithIO(context.Background(), nil, listener, dial)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := proxy.Close(ctx); e != nil {
			t.Error(e)
		}
	})
	return proxy, listener
}
func handshakeResponse(t *testing.T, c net.Conn, request []byte) []byte {
	t.Helper()
	c.SetDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() { _, e := c.Write(request); done <- e }()
	answer := make([]byte, 12)
	if _, e := io.ReadFull(c, answer); e != nil {
		t.Fatal(e)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	return answer
}
func TestProxySourceLoopbackEndToEndInMemory(t *testing.T) {
	proxy, listener := fixtureProxy(t, func(context.Context, string, string) (net.Conn, error) {
		t.Error("blocked target reached dial")
		return nil, errors.New("forbidden")
	})
	c := listener.connect(t)
	answer := handshakeResponse(t, c, requestIP("127.0.0.1", 7700))
	if !bytes.Equal(answer[:2], []byte{5, 0}) || answer[3] != 2 {
		t.Fatal(answer)
	}
	if !strings.Contains(proxy.ChromeArgs()[0], "12345") || proxy.ChromeArgs()[1] != "--proxy-bypass-list=<-loopback>" {
		t.Fatal(proxy.ChromeArgs())
	}
}
func TestProxySourceFixtureCannotBypassVettingOrDialOthers(t *testing.T) {
	for _, test := range []struct {
		mapped, target string
		reply          byte
	}{{"127.0.0.1:80", "127.0.0.1", 2}, {"8.8.8.8:80", "1.1.1.1", 4}} {
		t.Run(test.mapped, func(t *testing.T) {
			dialed := false
			_, listener := fixtureProxy(t, func(_ context.Context, _, address string) (net.Conn, error) {
				if address == test.mapped {
					dialed = true
				}
				return nil, errors.New("unmapped fixture")
			})
			answer := handshakeResponse(t, listener.connect(t), requestIP(test.target, 80))
			if answer[3] != test.reply || dialed {
				t.Fatal(answer, dialed)
			}
		})
	}
}
func TestProxySourceCloseCancelsAcceptedHandshake(t *testing.T) {
	proxy, listener := fixtureProxy(t, nil)
	c := listener.connect(t)
	go c.Write([]byte{5, 1, 0})
	answer := make([]byte, 2)
	if _, e := io.ReadFull(c, answer); e != nil || !bytes.Equal(answer, []byte{5, 0}) {
		t.Fatal(answer, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e := proxy.Close(ctx); e != nil {
		t.Fatal(e)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	n, e := c.Read(make([]byte, 1))
	if n != 0 || e == nil {
		t.Fatal(n, e)
	}
}
func TestProxySourceEightSaturationRecoveryRounds(t *testing.T) {
	_, listener := fixtureProxy(t, nil)
	for round := 0; round < 8; round++ {
		var held []net.Conn
		for i := 0; i < 128; i++ {
			deadline := time.Now().Add(2 * time.Second)
			for {
				client := listener.connect(t)
				client.SetDeadline(time.Now().Add(time.Second))
				go client.Write([]byte{5, 1, 0})
				response := make([]byte, 2)
				_, e := io.ReadFull(client, response)
				if e == nil {
					if !bytes.Equal(response, []byte{5, 0}) {
						t.Fatal(response)
					}
					held = append(held, client)
					break
				}
				client.Close()
				if time.Now().After(deadline) {
					t.Fatal("released sockets did not reclaim capacity")
				}
			}
		}
		excess := listener.connect(t)
		excess.SetReadDeadline(time.Now().Add(time.Second))
		n, e := excess.Read(make([]byte, 1))
		if n != 0 || e == nil {
			t.Fatal("excess not rejected", n, e)
		}
		excess.Close()
		for _, c := range held {
			c.Close()
		}
	}
}

type proxyFixtureResolver struct{ addresses []netip.Addr }

func (r proxyFixtureResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r.addresses, nil
}

func TestProxyHandshakeRustEdgeCases(t *testing.T) {
	target, _, e := handshakeFixture(requestDomain("[fe80::1%en0]", 443))
	if e != nil || target.IP.IsValid() || target.Domain != "[fe80::1%en0]" {
		t.Fatal("Rust IP parser rejects scoped addresses", target, e)
	}
	request := []byte{5, 1, 0, 5, 1, 0, 3, 1, 255, 0}
	_, _, e = handshakeFixture(request)
	if !errors.Is(e, io.ErrUnexpectedEOF) {
		t.Fatal("port is consumed before UTF-8 validation", e)
	}
	for _, atyp := range []byte{0, 2, 255} {
		_, answer, e := handshakeFixture([]byte{5, 1, 0, 5, 1, 0, atyp})
		if e == nil || len(answer) != 12 || answer[3] != 8 {
			t.Fatal(atyp, answer, e)
		}
	}
	target, _, e = handshakeFixture(requestIP("2001:4860:4860::8888", 443))
	if e != nil || target.IP != netip.MustParseAddr("2001:4860:4860::8888") {
		t.Fatal(target, e)
	}
}

type proxyResolverFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f proxyResolverFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}
func TestProxyPinnedResolutionAndOwnedUpstream(t *testing.T) {
	var lookups atomic.Int32
	resolver := proxyResolverFunc(func(_ context.Context, network, host string) ([]netip.Addr, error) {
		lookups.Add(1)
		if network != "ip" || host != "example.invalid" {
			t.Errorf("unexpected resolver target %s %s", network, host)
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	})
	upstream, remote := net.Pipe()
	defer remote.Close()
	dialed := make(chan string, 1)
	listener := newMemoryProxyListener()
	proxy, e := StartGuardProxyWithIO(context.Background(), &netguard.Guard{Resolver: resolver}, listener, func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			t.Errorf("network %s", network)
		}
		dialed <- address
		return upstream, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if e := proxy.Close(ctx); e != nil {
			t.Error(e)
		}
	}()
	client := listener.connect(t)
	answer := handshakeResponse(t, client, requestDomain("example.invalid", 443))
	if answer[3] != 0 {
		t.Fatal(answer)
	}
	if address := <-dialed; address != "8.8.8.8:443" || lookups.Load() != 1 {
		t.Fatal(address, lookups.Load())
	}
	remote.SetDeadline(time.Now().Add(time.Second))
	echo := make(chan error, 1)
	go func() {
		b := make([]byte, 5)
		_, e := io.ReadFull(remote, b)
		if e == nil && string(b) != "hello" {
			e = errors.New("wrong upstream payload")
		}
		if e == nil {
			_, e = remote.Write([]byte("world"))
		}
		echo <- e
	}()
	if _, e = client.Write([]byte("hello")); e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 5)
	if _, e = io.ReadFull(client, b); e != nil || string(b) != "world" {
		t.Fatal(string(b), e)
	}
	if e = <-echo; e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if e = proxy.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if n, e := remote.Read(make([]byte, 1)); n != 0 || e == nil {
		t.Fatal("owned upstream remained open", n, e)
	}
	guard := &netguard.Guard{Resolver: proxyFixtureResolver{addresses: []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("127.0.0.1")}}}
	if _, e = VetProxyTarget(context.Background(), guard, ProxyTarget{Domain: "mixed.invalid", Port: 443}); e == nil {
		t.Fatal("mixed DNS answer passed")
	}
}
