package redis

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"github.com/itzikiusa/otto-plugin-connectors/internal/core"
	"math/big"
	"net"

	"testing"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
)

func ptr(s string) *string { return &s }
func fixtureCert(t *testing.T, name string) (tls.Certificate, string, string) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 100))
	if e != nil {
		t.Fatal(e)
	}
	cert := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	raw, e := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	rawKey, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey}))
	pair, e := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if e != nil {
		t.Fatal(e)
	}
	return pair, certPEM, keyPEM
}
func TestTLSExplicitCAClientCredentialsAndTunnelSNI(t *testing.T) {
	server, serverPEM, _ := fixtureCert(t, "redis.fixture")
	_, clientPEM, clientKey := fixtureCert(t, "client.fixture")
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(clientPEM))
	listener, e := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{server}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, MinVersion: tls.VersionTLS12})
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, e := listener.Accept()
		if e != nil {
			done <- e
			return
		}
		defer conn.Close()
		wire := conn.(*tls.Conn)
		if e = wire.Handshake(); e != nil {
			done <- e
			return
		}
		state := wire.ConnectionState()
		if state.ServerName != "redis.fixture" || len(state.PeerCertificates) != 1 {
			done <- net.InvalidAddrError("SNI/client identity changed")
			return
		}
		done <- nil
	}()
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	cfg := dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: port, TLS: dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: true, CACert: &serverPEM, ClientCert: &clientPEM, ClientKey: &clientKey}}
	cfg.Params = map[string]json.RawMessage{"__tunnel_host": []byte(`"redis.fixture"`)}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, e := dialWire(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
func TestTLSHostnameCARefusalAndSourceUnverifiedMode(t *testing.T) {
	server, serverPEM, _ := fixtureCert(t, "redis.fixture")
	_, wrongPEM, _ := fixtureCert(t, "wrong.fixture")
	for _, tc := range []struct {
		name           string
		verify         bool
		ca, serverName string
		ok             bool
	}{{"verified", true, serverPEM, "redis.fixture", true}, {"wrong-name", true, serverPEM, "wrong.fixture", false}, {"wrong-ca", true, wrongPEM, "redis.fixture", false}, {"source-unverified", false, wrongPEM, "wrong.fixture", true}} {
		t.Run(tc.name, func(t *testing.T) {
			l, e := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{server}, MinVersion: tls.VersionTLS12})
			if e != nil {
				t.Fatal(e)
			}
			defer l.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				c, e := l.Accept()
				if e == nil {
					defer c.Close()
					c.(*tls.Conn).Handshake()
				}
			}()
			cfg := dbconfig.ResolvedConfig{Host: "127.0.0.1", Port: uint16(l.Addr().(*net.TCPAddr).Port), TLS: dbconfig.TLSConfig{Mode: dbconfig.Required, Verify: tc.verify, CACert: &tc.ca, ServerName: &tc.serverName}}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			c, e := dialWire(ctx, cfg)
			if (e == nil) != tc.ok {
				t.Fatal("verification mismatch", e)
			}
			if c != nil {
				c.Close()
			}
			<-done
		})
	}
}
func TestTLSRejectsMalformedOrPartialClientMaterial(t *testing.T) {
	_, ca, key := fixtureCert(t, "fixture")
	for _, tc := range []dbconfig.TLSConfig{{CACert: ptr("not certificate")}, {ClientCert: &ca}, {ClientKey: &key}, {ClientCert: &ca, ClientKey: ptr("bad key")}} {
		if _, e := makeTLS(dbconfig.ResolvedConfig{Host: "localhost", TLS: tc}); e == nil {
			t.Fatal("malformed/partial TLS identity accepted")
		}
	}
	c, e := makeTLS(dbconfig.ResolvedConfig{Host: "endpoint", TLS: dbconfig.TLSConfig{ServerName: ptr("explicit")}, Params: map[string]json.RawMessage{"__tunnel_host": []byte(`"original"`)}})
	if e != nil || c.ServerName != "explicit" {
		t.Fatal("explicit SNI precedence", e)
	}

}

func TestTLSRejectsMalformedCertificateFollowingValidCA(t *testing.T) {
	_, valid, _ := fixtureCert(t, "fixture")
	malformed := valid + "\n-----BEGIN CERTIFICATE-----\nYWJj\n-----END CERTIFICATE-----\n"
	if _, err := makeTLS(dbconfig.ResolvedConfig{Host: "fixture", TLS: dbconfig.TLSConfig{CACert: &malformed}}); err == nil {
		t.Fatal("invalid certificate in mixed CA bundle ignored")
	}
}

func TestTLSInvalidConfigurationRetainsInvalidErrorKind(t *testing.T) {
	for _, cfg := range []dbconfig.TLSConfig{{CACert: ptr("not certificate")}, {ClientCert: ptr("certificate-without-key")}} {
		_, err := makeTLS(dbconfig.ResolvedConfig{Host: "localhost", TLS: cfg})
		var detail core.Error
		if !errors.As(err, &detail) || detail.Kind != core.Invalid {
			t.Errorf("invalid TLS config lost source error kind: %v", err)
		}
	}
	original := core.Error{Kind: core.Invalid, Detail: "invalid fixture configuration"}
	var detail core.Error
	if err := upstream(original); !errors.As(err, &detail) || detail.Kind != core.Invalid {
		t.Errorf("native wrapper changed source error kind: %v", err)
	}
}
