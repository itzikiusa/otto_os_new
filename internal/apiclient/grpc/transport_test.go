package grpcclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"net"
	"net/netip"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/netguard"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type countedListener struct {
	net.Listener
	count atomic.Int32
}

func (l *countedListener) Accept() (net.Conn, error) {
	c, e := l.Listener.Accept()
	if e == nil {
		l.count.Add(1)
	}
	return c, e
}

type resolverFixture struct{ calls atomic.Int32 }

func (r *resolverFixture) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	r.calls.Add(1)
	return []netip.Addr{netip.MustParseAddr("2001:4860:4860::8888"), netip.MustParseAddr("8.8.8.8")}, nil
}
func TestActualTLSRootsIdentityAndVettedPinning(t *testing.T) {
	cert, roots := testwire.Certificate(t, "fixture.public")
	var sni atomic.Value
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer(g.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) { sni.Store(hello.ServerName); return nil, nil }})))
	go server.Serve(listener)
	defer server.Stop()
	resolver := new(resolverFixture)
	e, _ := New(Options{Guard: &netguard.Guard{Resolver: resolver}, SystemRoots: func() (*x509.CertPool, error) { return roots, nil }})
	defer e.Close()
	var dialed string
	e.dialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = address
		return (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, release, err := e.channel(ctx, "grpcs://fixture.public", false)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if dialed != "8.8.8.8:443" || resolver.calls.Load() != 1 || sni.Load() != "fixture.public" || conn.GetState() != connectivity.Ready {
		t.Fatal("pin/identity lost", dialed, resolver.calls.Load(), sni.Load())
	}
	bad, _ := New(Options{SystemRoots: func() (*x509.CertPool, error) { return roots, nil }})
	defer bad.Close()
	bad.dialContext = e.dialContext
	short, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	if _, err = bad.dial(short, "https://wrong.public", true); err == nil {
		t.Fatal("wrong identity accepted")
	}
}
func TestChannelReuseForgetKeepsOldLeaseAndClose(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	counted := &countedListener{Listener: listener}
	server := g.NewServer()
	go server.Serve(counted)
	defer server.Stop()
	e, _ := New(Options{})
	defer e.Close()
	url := "http://" + listener.Addr().String()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	a, releaseA, err := e.channel(ctx, url, true)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		b, release, err := e.channel(ctx, url, true)
		if err != nil || b != a {
			t.Fatal("not reused", err)
		}
		release()
	}
	// A connected socket can return before the peer accept goroutine runs.
	deadline := time.Now().Add(time.Second)
	for counted.count.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if counted.count.Load() != 1 {
		t.Fatal("extra TCP connection", counted.count.Load())
	}
	e.forget(url, true)
	b, releaseB, err := e.channel(ctx, url, true)
	deadline = time.Now().Add(time.Second)
	for counted.count.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if err != nil || b == a || counted.count.Load() != 2 {
		t.Fatal("forget did not redial", err)
	}
	if a.GetState() == connectivity.Shutdown {
		t.Fatal("retired active lease closed")
	}
	releaseA()
	if a.GetState() != connectivity.Shutdown {
		t.Fatal("old ownership leaked")
	}
	releaseB()
	if err = e.Close(); err != nil || b.GetState() != connectivity.Shutdown {
		t.Fatal("close failed", err)
	}
	if _, err = e.Describe(ctx, DescribeRequest{Proto: sampleProto}); err == nil {
		t.Fatal("closed engine accepted work")
	}
}

func TestRefusedConnectionIsAnImmediateUpstreamError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + listener.Addr().String()
	listener.Close()
	e, _ := New(Options{})
	defer e.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	_, err = e.dial(ctx, url, true)
	if err == nil || !strings.Contains(err.Error(), "connect failed:") || !strings.Contains(strings.ToLower(err.Error()), "connection refused") || time.Since(started) > time.Second {
		t.Fatal("source connect failure was retried until deadline", time.Since(started), err)
	}
}

func TestChannelTTLExpiresFromLastAcquireAndRetainsHeldLease(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer()
	go server.Serve(listener)
	defer server.Stop()
	e, _ := New(Options{})
	defer e.Close()
	url := "http://" + listener.Addr().String()
	a, releaseA, err := e.channel(context.Background(), url, true)
	if err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	entry := e.channels["true\n"+url]
	entry.used = time.Now().Add(-3 * time.Minute)
	e.mu.Unlock()
	b, releaseB, err := e.channel(context.Background(), url, true)
	if err != nil || a == b {
		t.Fatal("expired cached lease was reused", err)
	}
	if a.GetState() == connectivity.Shutdown {
		t.Fatal("expired but active lease closed")
	}
	releaseA()
	if a.GetState() != connectivity.Shutdown {
		t.Fatal("expired ownership not released")
	}
	releaseB()
}

// Intentional source correction: AllowLocal changes address authorization only;
// it never downgrades the explicitly requested grpcs transport to cleartext.
func TestAllowLocalGRPCSPreservesTLSAndRejectsPlainPeer(t *testing.T) {
	cert, roots := testwire.Certificate(t, "127.0.0.1")
	var handshakes atomic.Int32
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := g.NewServer(g.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{cert}, GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { handshakes.Add(1); return nil, nil }})))
	go server.Serve(listener)
	defer server.Stop()
	e, err := New(Options{SystemRoots: func() (*x509.CertPool, error) { return roots, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, release, err := e.channel(ctx, "grpcs://"+listener.Addr().String(), true)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if handshakes.Load() != 1 || conn.GetState() != connectivity.Ready {
		t.Fatal("local grpcs did not complete verified TLS", handshakes.Load())
	}
	bad, err := New(Options{SystemRoots: func() (*x509.CertPool, error) { return x509.NewCertPool(), nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Close()
	if _, _, err = bad.channel(ctx, "grpcs://"+listener.Addr().String(), true); err == nil {
		t.Fatal("AllowLocal bypassed root validation")
	}
	seen := make(chan byte, 1)
	plain := testwire.Listen(t, func(c net.Conn) {
		var b [1]byte
		if _, err := c.Read(b[:]); err == nil {
			seen <- b[0]
		}
		_, _ = c.Write([]byte("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n"))
	})
	if _, _, err = e.channel(ctx, "grpcs://"+plain.Address(), true); err == nil {
		t.Fatal("grpcs accepted a plaintext peer")
	}
	select {
	case first := <-seen:
		if first != 0x16 {
			t.Fatalf("sent cleartext instead of TLS ClientHello: %x", first)
		}
	case <-ctx.Done():
		t.Fatal("plaintext fixture did not observe client bytes")
	}
}
