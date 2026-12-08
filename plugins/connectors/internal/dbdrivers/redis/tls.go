package redis

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/itzikiusa/otto-plugin-connectors/internal/dbconfig"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/tlsroots"
)

func nonempty(p *string) string {
	if p != nil {
		return *p
	}
	return ""
}
func makeTLS(cfg dbconfig.ResolvedConfig) (*tls.Config, error) {
	t := cfg.TLS
	roots, err := x509.SystemCertPool()
	if ca := nonempty(t.CACert); ca != "" {
		certs, e := tlsroots.ParseCertificates([]byte(ca))
		if e != nil {
			return nil, invalid("redis: " + e.Error())
		}
		roots = x509.NewCertPool()
		for _, cert := range certs {
			roots.AddCert(cert)
		}
	} else if (err != nil || roots == nil) && t.Verify {
		return nil, fmt.Errorf("redis: no system TLS roots available")
	}
	name := nonempty(t.ServerName)
	if name == "" {
		name = nonempty(cfg.ParamString("__tunnel_host"))
	}
	if name == "" {
		name = cfg.Host
	}
	config := &tls.Config{RootCAs: roots, ServerName: name, InsecureSkipVerify: !t.Verify, MinVersion: tls.VersionTLS12} // Source explicitly permits verification disabled.
	cert, key := nonempty(t.ClientCert), nonempty(t.ClientKey)
	if (cert == "") != (key == "") {
		return nil, invalid("redis: client TLS certificate and key must both be provided")
	}
	if cert != "" {
		pair, e := tls.X509KeyPair([]byte(cert), []byte(key))
		if e != nil {
			return nil, invalid("redis: invalid client TLS identity: " + e.Error())
		}
		config.Certificates = []tls.Certificate{pair}
	}
	return config, nil
}
func dialWire(ctx context.Context, cfg dbconfig.ResolvedConfig) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))))
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) {
			// The bundled driver exposes the POSIX refusal without the dial wrapper.
			return nil, fmt.Errorf("Connection refused (os error %d)", syscall.ECONNREFUSED)
		}
		return nil, err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		if err = tcp.SetNoDelay(true); err != nil {
			conn.Close()
			return nil, err
		}
	}
	if !cfg.TLS.Enabled() {
		return conn, nil
	}
	config, err := makeTLS(cfg)
	if err != nil {
		conn.Close()
		return nil, err
	}
	secured := tls.Client(conn, config)
	if err = secured.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return secured, nil
}
