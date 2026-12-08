package proxy

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/sshplan"
	"otto/internal/sshruntime"
)

type proxySSHFixture struct {
	mu          sync.Mutex
	once        sync.Once
	done        chan struct{}
	listener    net.Listener
	connections map[net.Conn]struct{}
	wg          sync.WaitGroup
	requests    chan Endpoint
	hold        bool
	tlsConfig   *tls.Config
}

func newProxySSHFixture(t *testing.T, hold bool) *proxySSHFixture {
	t.Helper()
	p := &proxySSHFixture{done: make(chan struct{}), connections: make(map[net.Conn]struct{}), requests: make(chan Endpoint, 128), hold: hold}
	t.Cleanup(func() { p.Kill(); p.wg.Wait() })
	return p
}
func (p *proxySSHFixture) Wait() error { <-p.done; return nil }
func (p *proxySSHFixture) Kill() error {
	p.once.Do(func() {
		p.mu.Lock()
		close(p.done)
		if p.listener != nil {
			p.listener.Close()
		}
		for c := range p.connections {
			c.Close()
		}
		p.mu.Unlock()
	})
	return nil
}
func (p *proxySSHFixture) start(_ context.Context, spec sshplan.CommandSpec, stderr io.Writer) (sshruntime.Process, error) {
	var address string
	for i, arg := range spec.Args {
		if arg == "-D" && i+1 < len(spec.Args) {
			address = spec.Args[i+1]
		}
	}
	if address == "" {
		return nil, fmt.Errorf("missing SOCKS forwarding option")
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	p.listener = listener
	p.mu.Unlock()
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			select {
			case <-p.done:
				p.mu.Unlock()
				conn.Close()
				return
			default:
			}
			p.connections[conn] = struct{}{}
			p.wg.Add(1)
			p.mu.Unlock()
			go p.serve(conn)
		}
	}()
	_, port, _ := net.SplitHostPort(address)
	fmt.Fprintf(stderr, "debug1: Local forwarding listening on 127.0.0.1 port %s.\n", port)
	return p, nil
}
func (p *proxySSHFixture) serve(conn net.Conn) {
	defer p.wg.Done()
	defer conn.Close()
	defer func() { p.mu.Lock(); delete(p.connections, conn); p.mu.Unlock() }()
	var greeting [2]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil {
		return
	}
	if greeting[0] != 5 {
		return
	}
	methods := make([]byte, greeting[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if p.hold {
		p.requests <- Endpoint{Host: "pending greeting"}
		io.Copy(io.Discard, conn)
		return
	}
	if writeAll(conn, []byte{5, 0}) != nil {
		return
	}
	var request [5]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil {
		return
	}
	// Domain form is required: broker names must resolve behind the SSH jump.
	if !bytes.Equal(request[:4], []byte{5, 1, 0, 3}) {
		return
	}
	host := make([]byte, request[4])
	if _, err := io.ReadFull(conn, host); err != nil {
		return
	}
	var port [2]byte
	if _, err := io.ReadFull(conn, port[:]); err != nil {
		return
	}
	p.requests <- Endpoint{string(host), binary.BigEndian.Uint16(port[:])}
	if writeAll(conn, []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}) != nil {
		return
	}
	var upstream net.Conn = conn
	if p.tlsConfig != nil {
		secured := tls.Server(conn, p.tlsConfig)
		if secured.Handshake() != nil {
			return
		}
		upstream = secured
	}
	// Echo complete ordinary frames; no Kafka feature response is synthesized.
	for {
		frame, err := proxyReadFrame(upstream)
		if err != nil {
			return
		}
		if proxyWriteFrame(upstream, frame) != nil {
			return
		}
	}
}

func TestSourceProxyHealthyConnectionsReleaseDialPermit(t *testing.T) {
	p := newProxySSHFixture(t, false)
	tunnel, err := OpenBrokerTunnel(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "broker.private.fixture:9092", false, false, proxyFixtureOptions(p))
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	for i := 0; i < 65; i++ {
		conn, err := net.DialTimeout("tcp4", tunnel.LocalBootstrap(), time.Second)
		if err != nil {
			t.Fatal(i, err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		frame := i32(i16(i16(nil, 0), 7), int32(i))
		if err = proxyWriteFrame(conn, frame); err != nil {
			t.Fatal(i, err)
		}
		if got, err := proxyReadFrame(conn); err != nil || !bytes.Equal(got, frame) {
			t.Fatal(i, got, err)
		}
	}
	if len(tunnel.state.dialSlots) != 0 {
		t.Fatal("healthy connections retained dial permits")
	}
}

func proxyTLSFixture(t *testing.T, hostname string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: hostname}, DNSNames: []string{hostname}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}

func TestSourceProxyTLSVerificationAndSkipThroughSOCKS(t *testing.T) {
	for _, tc := range []struct {
		name, hostname       string
		trust, skip, success bool
	}{
		{"trusted", "broker.private.fixture", true, false, true},
		{"untrusted", "broker.private.fixture", false, false, false},
		{"wrong-host", "different.private.fixture", true, false, false},
		{"source-skip", "different.private.fixture", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProxySSHFixture(t, false)
			cert, roots := proxyTLSFixture(t, tc.hostname)
			p.tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
			options := proxyFixtureOptions(p)
			if tc.trust {
				options.TLSConfig = &tls.Config{RootCAs: roots}
			}
			tunnel, err := OpenBrokerTunnel(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "broker.private.fixture:9094", true, tc.skip, options)
			if err != nil {
				t.Fatal(err)
			}
			defer tunnel.Close()
			conn, err := net.DialTimeout("tcp4", tunnel.LocalBootstrap(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(2 * time.Second))
			frame := i32(i16(i16(nil, 0), 7), 9)
			err = proxyWriteFrame(conn, frame)
			var got []byte
			if err == nil {
				got, err = proxyReadFrame(conn)
			}
			if (err == nil) != tc.success {
				t.Fatal("TLS success", err == nil, "expected", tc.success, err)
			}
			if err == nil && !bytes.Equal(got, frame) {
				t.Fatal(got)
			}
		})
	}
}
func proxyFixtureOptions(p *proxySSHFixture) Options {
	return Options{SSH: sshruntime.Options{Starter: sshruntime.StarterFunc(p.start), Dial: func(context.Context, uint16) error { return nil }, ReadyTimeout: time.Second, PollInterval: time.Millisecond}}
}

func TestSourceBrokerTunnelSOCKSRemoteDNSAndOwnedClose(t *testing.T) {
	p := newProxySSHFixture(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tunnel, err := OpenBrokerTunnel(ctx, sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "broker.private.fixture:19092,broker.private.fixture:19092", false, false, proxyFixtureOptions(p))
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	locals := strings.Split(tunnel.LocalBootstrap(), ",")
	if len(locals) != 2 || locals[0] != locals[1] || !strings.HasPrefix(tunnel.SOCKSURL(), "socks5h://127.0.0.1:") || !tunnel.IsAlive() {
		t.Fatal(locals, tunnel.SOCKSURL())
	}
	_, portText, _ := net.SplitHostPort(locals[0])
	port, _ := strconv.ParseUint(portText, 10, 16)
	if endpoint, ok := tunnel.RealEndpoint(uint16(port)); !ok || endpoint != (Endpoint{"broker.private.fixture", 19092}) {
		t.Fatal(endpoint, ok)
	}
	conn, err := net.DialTimeout("tcp4", locals[0], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	frame := i32(i16(i16(nil, 0), 7), 9)
	if err = proxyWriteFrame(conn, frame); err != nil {
		t.Fatal(err)
	}
	got, err := proxyReadFrame(conn)
	if err != nil || !bytes.Equal(got, frame) {
		t.Fatal(got, err)
	}
	select {
	case endpoint := <-p.requests:
		if endpoint != (Endpoint{"broker.private.fixture", 19092}) {
			t.Fatal(endpoint)
		}
	case <-time.After(time.Second):
		t.Fatal("SOCKS request absent")
	}
	cancel()
	closed := make(chan struct{})
	go func() { tunnel.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("owned proxy shutdown did not join")
	}
	if tunnel.IsAlive() {
		t.Fatal("SSH child remained alive")
	}
	if _, err = conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("active connection survived shutdown")
	}
	if _, err = net.DialTimeout("tcp4", locals[0], 50*time.Millisecond); err == nil {
		t.Fatal("listener survived shutdown")
	}
}

func TestSourceBrokerTunnelEmptyBootstrapClosesSSH(t *testing.T) {
	p := newProxySSHFixture(t, false)
	tunnel, err := OpenBrokerTunnel(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, " , ", false, false, proxyFixtureOptions(p))
	if err == nil || tunnel != nil || err.Error() != "invalid: no bootstrap servers to tunnel" {
		t.Fatal(tunnel, err)
	}
	select {
	case <-p.done:
	case <-time.After(time.Second):
		t.Fatal("constructor failure leaked SSH child")
	}
}

func TestSourceProxySheds65thPendingSOCKSDialAndJoins(t *testing.T) {
	p := newProxySSHFixture(t, true)
	tunnel, err := OpenBrokerTunnel(context.Background(), sshplan.TunnelConfig{Host: "jump.fixture", Port: 22}, "broker.private.fixture:9092", false, false, proxyFixtureOptions(p))
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	for i := 0; i < 64; i++ {
		conn, err := net.DialTimeout("tcp4", tunnel.LocalBootstrap(), time.Second)
		if err != nil {
			t.Fatal(i, err)
		}
		defer conn.Close()
		select {
		case <-p.requests:
		case <-time.After(time.Second):
			t.Fatal("pending SOCKS admission", i)
		}
	}
	conn, err := net.DialTimeout("tcp4", tunnel.LocalBootstrap(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err = conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("65th pending dial was retained")
	}
	select {
	case <-p.requests:
		t.Fatal("65th upstream dial bypassed semaphore")
	default:
	}
	done := make(chan struct{})
	go func() { tunnel.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pending SOCKS shutdown was not joined")
	}
}
