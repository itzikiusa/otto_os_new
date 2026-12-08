package netguard

import (
	"bufio"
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
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type sourceWireReceipt struct {
	line, host, authorization string
	connect                   string
	tls                       bool
}

func sourceReadHeaders(r *bufio.Reader) (string, http.Header, error) {
	line, e := r.ReadString('\n')
	if e != nil {
		return "", nil, e
	}
	header := make(http.Header)
	for {
		h, e := r.ReadString('\n')
		if e != nil {
			return "", nil, e
		}
		if h == "\r\n" {
			return strings.TrimSuffix(line, "\r\n"), header, nil
		}
		key, value, ok := strings.Cut(strings.TrimSuffix(h, "\r\n"), ":")
		if ok {
			header.Add(key, strings.TrimSpace(value))
		}
	}
}
func sourceTLSFixture(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "public.example"}, DNSNames: []string{"public.example", "proxy.example"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: cert}, roots
}
func sourceTransportPeer(t *testing.T, mode string, certificate tls.Certificate, receipt chan<- sourceWireReceipt) net.Conn {
	t.Helper()
	a, b := net.Pipe()
	_ = a.SetDeadline(time.Now().Add(5 * time.Second))
	_ = b.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan struct{})
	t.Cleanup(func() { a.Close(); b.Close(); <-done })
	go func() {
		defer close(done)
		defer b.Close()
		var conn net.Conn = b
		result := sourceWireReceipt{}
		fail := func(e error) { receipt <- sourceWireReceipt{line: "fixture error: " + e.Error()} }
		serverTLS := func() bool {
			secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
			if e := secured.Handshake(); e != nil {
				fail(e)
				return false
			}
			result.tls = true
			conn = secured
			return true
		}
		if mode == "https-proxy" || mode == "https-connect" {
			if !serverTLS() {
				return
			}
		}
		if mode == "socks" || mode == "socks-tls" {
			var hello [3]byte
			if _, e := io.ReadFull(conn, hello[:]); e != nil {
				fail(e)
				return
			}
			if hello != [3]byte{5, 1, 0} {
				fail(fmt.Errorf("socks hello %v", hello))
				return
			}
			if _, e := conn.Write([]byte{5, 0}); e != nil {
				fail(e)
				return
			}
			var request [10]byte
			if _, e := io.ReadFull(conn, request[:]); e != nil {
				fail(e)
				return
			}
			if string(request[:4]) != string([]byte{5, 1, 0, 1}) || string(request[4:8]) != string([]byte{8, 8, 8, 8}) {
				fail(fmt.Errorf("unvetted SOCKS target %v", request))
				return
			}
			port := uint16(80)
			if mode == "socks-tls" {
				port = 443
			}
			if binary.BigEndian.Uint16(request[8:]) != port {
				fail(fmt.Errorf("SOCKS port %v", request))
				return
			}
			if _, e := conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); e != nil {
				fail(e)
				return
			}
		}
		if mode == "connect" || mode == "https-connect" {
			line, _, e := sourceReadHeaders(bufio.NewReader(conn))
			if e != nil {
				fail(e)
				return
			}
			result.connect = line
			if _, e = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); e != nil {
				fail(e)
				return
			}
		}
		if mode == "tls" || mode == "socks-tls" || mode == "connect" || mode == "https-connect" {
			if !serverTLS() {
				return
			}
		}
		line, headers, e := sourceReadHeaders(bufio.NewReader(conn))
		if e != nil {
			fail(e)
			return
		}
		result.line = line
		result.host = headers.Get("Host")
		result.authorization = headers.Get("Authorization")
		receipt <- result
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	}()
	return a
}
func TestSourceGETExactPrivateWireAcrossProxyAndTLS(t *testing.T) {
	certificate, roots := sourceTLSFixture(t)
	for _, mode := range []string{"direct", "http-proxy", "socks", "tls", "socks-tls", "connect", "https-proxy", "https-connect"} {
		t.Run(mode, func(t *testing.T) {
			g := sourcePercentGuard("8.8.8.8")
			scheme := "http"
			wantAddress := "8.8.8.8:80"
			switch mode {
			case "tls":
				scheme = "https"
				wantAddress = "8.8.8.8:443"
			case "socks", "socks-tls":
				proxy, _ := url.Parse("socks5://127.0.0.1:1080")
				g.Proxy = http.ProxyURL(proxy)
				wantAddress = "127.0.0.1:1080"
				if mode == "socks-tls" {
					scheme = "https"
				}
			case "http-proxy", "connect":
				proxy, _ := url.Parse("http://127.0.0.1:8080")
				g.Proxy = http.ProxyURL(proxy)
				wantAddress = "127.0.0.1:8080"
				if mode == "connect" {
					scheme = "https"
				}
			case "https-proxy", "https-connect":
				proxy, _ := url.Parse("https://proxy.example:8443")
				g.Proxy = http.ProxyURL(proxy)
				wantAddress = "8.8.8.8:8443"
				if mode == "https-connect" {
					scheme = "https"
				}
			}
			receipt := make(chan sourceWireReceipt, 1)
			g.DialContext = func(_ context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != wantAddress {
					return nil, fmt.Errorf("unvetted dial %s %s expected %s", network, address, wantAddress)
				}
				return sourceTransportPeer(t, mode, certificate, receipt), nil
			}
			base := g.NewClientWithOptions(ClientOptions{DisableCompression: true})
			defer base.CloseIdleConnections()
			transport, e := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: base.Transport, TLSRoots: roots})
			if e != nil {
				t.Fatal(e)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			request, e := NewSourceGETRequest(ctx, scheme+"://public.example//other.example/a%%b?x=%3")
			if e != nil {
				t.Fatal(e)
			}
			request.Host = "override.example"
			response, e := transport.RoundTrip(request)
			if e != nil {
				t.Fatal(e)
			}
			body, e := io.ReadAll(response.Body)
			response.Body.Close()
			if e != nil || string(body) != "ok" {
				t.Fatal(string(body), e)
			}
			got := <-receipt
			wantTarget := "//other.example/a%%b?x=%3"
			if mode == "http-proxy" || mode == "https-proxy" {
				wantTarget = "http://public.example" + wantTarget
			}
			if got.line != "GET "+wantTarget+" HTTP/1.1" || got.host != "override.example" {
				t.Fatal(got, wantTarget)
			}
			if mode == "connect" || mode == "https-connect" {
				if got.connect != "CONNECT public.example:443 HTTP/1.1" {
					t.Fatal(got)
				}
			}
			if scheme == "https" || mode == "https-proxy" {
				if !got.tls {
					t.Fatal("TLS not verified")
				}
			}
		})
	}
}
func TestSourceGETAuthorityAndMetadataBinding(t *testing.T) {
	g := sourcePercentGuard("8.8.8.8")
	base := g.NewClient()
	defer base.CloseIdleConnections()
	transport, e := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: base.Transport})
	if e != nil {
		t.Fatal(e)
	}
	g.DialContext = func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("stale or denied metadata dialed")
		return nil, nil
	}
	request, e := NewSourceGETRequest(context.Background(), "http://public.example/a%%b")
	if e != nil {
		t.Fatal(e)
	}
	request.URL.Host = "127.0.0.1"
	if _, e = transport.RoundTrip(request); e == nil {
		t.Fatal("stale metadata accepted")
	}
	for _, raw := range []string{"http://127.0.0.1/a%%b", "http://[::1]/a%%b", "http://public.example@127.0.0.1/a%%b", "http://127%2e0%2e0%2e1/a%%b"} {
		if e = g.CheckURL(context.Background(), raw); e == nil || !strings.Contains(e.Error(), "blocked address") {
			t.Fatal(raw, e)
		}
	}
	if href, e := SourceGETURL(request); e == nil || href != "" {
		t.Fatal("source URL accessor accepted changed request", href, e)
	}
}
