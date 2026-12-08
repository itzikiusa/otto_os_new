package kafka

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func unexpectedDial(context.Context, Endpoint) (net.Conn, error) {
	return nil, errors.New("unexpected broker dial")
}

func TestProxyPreservesUpstreamNameAndJoinsPendingDial(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dialed := make(chan Endpoint, 1)
	joined := make(chan struct{})
	proxy, err := OpenProxy(ctx, "broker.private.fixture:19092,broker.private.fixture:19092", func(ctx context.Context, endpoint Endpoint) (net.Conn, error) {
		dialed <- endpoint
		<-ctx.Done()
		close(joined)
		return nil, ctx.Err()
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	locals := strings.Split(proxy.LocalBootstrap(), ",")
	if len(locals) != 2 || locals[0] != locals[1] || !strings.HasPrefix(locals[0], "127.0.0.1:") {
		t.Fatal(locals)
	}
	conn, err := net.DialTimeout("tcp4", locals[0], time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	port := uint16(conn.RemoteAddr().(*net.TCPAddr).Port)
	want := Endpoint{Host: "broker.private.fixture", Port: 19092}
	if endpoint, ok := proxy.RealEndpoint(port); !ok || endpoint != want {
		t.Fatal(endpoint, ok)
	}
	select {
	case endpoint := <-dialed:
		if endpoint != want {
			t.Fatal(endpoint)
		}
	case <-time.After(time.Second):
		t.Fatal("upstream dial did not start")
	}
	cancel()
	select {
	case <-proxy.state.closeDone:
	case <-time.After(time.Second):
		t.Fatal("context cancellation did not close the proxy and join the dial")
	}
	select {
	case <-joined:
	default:
		t.Fatal("close returned before the dial completed")
	}
	if reopened, err := net.DialTimeout("tcp4", locals[0], 50*time.Millisecond); err == nil {
		reopened.Close()
		t.Fatal("local listener survived close")
	}
}

func TestSourceProxySheds65thPendingDialAndJoins(t *testing.T) {
	requests := make(chan struct{}, 65)
	proxy, err := OpenProxy(context.Background(), "broker.private.fixture:9092", func(ctx context.Context, _ Endpoint) (net.Conn, error) {
		requests <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	for i := 0; i < 64; i++ {
		conn, err := net.DialTimeout("tcp4", proxy.LocalBootstrap(), time.Second)
		if err != nil {
			t.Fatal(i, err)
		}
		defer conn.Close()
		select {
		case <-requests:
		case <-time.After(time.Second):
			t.Fatal("pending dial admission", i)
		}
	}
	conn, err := net.DialTimeout("tcp4", proxy.LocalBootstrap(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("65th pending dial was retained")
	} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatal("65th client was left waiting")
	}
	select {
	case <-requests:
		t.Fatal("65th upstream dial bypassed semaphore")
	default:
	}
	done := make(chan struct{})
	go func() { proxy.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pending dial shutdown was not joined")
	}
}

func TestSourceProxyTLSVerificationAndSkip(t *testing.T) {
	const brokerName = "broker.private.fixture"
	for _, tc := range []struct {
		name, hostname       string
		trust, skip, success bool
	}{
		{"trusted", brokerName, true, false, true},
		{"untrusted", brokerName, false, false, false},
		{"wrong-host", "different.private.fixture", true, false, false},
		{"source-skip", "different.private.fixture", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cert, roots := proxyTLSFixture(t, tc.hostname)
			if !tc.trust {
				roots = x509.NewCertPool()
			}
			config := &tls.Config{RootCAs: roots, InsecureSkipVerify: tc.skip}
			serverConfig := &tls.Config{Certificates: []tls.Certificate{cert}}
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				peer, err := listener.Accept()
				if err != nil {
					return
				}
				defer peer.Close()
				server := tls.Server(peer, serverConfig)
				frame, err := proxyReadFrame(server)
				if err == nil {
					_ = proxyWriteFrame(server, frame)
				}
			}()
			proxy, err := OpenProxy(context.Background(), brokerName+":9094", func(ctx context.Context, _ Endpoint) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp4", listener.Addr().String())
			}, config)
			if err != nil {
				t.Fatal(err)
			}
			defer proxy.Close()
			conn, err := net.DialTimeout("tcp4", proxy.LocalBootstrap(), time.Second)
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
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				t.Fatal("TLS fixture timed out without rejecting the handshake")
			}
			if err == nil && !bytes.Equal(got, frame) {
				t.Fatal(got)
			}
			proxy.Close()
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("TLS fixture did not join")
			}
		})
	}
}

func proxyTLSFixture(t *testing.T, hostname string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{hostname},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:        true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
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
