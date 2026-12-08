package testwire_test

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"github.com/itzikiusa/otto-plugin-connectors/internal/dbdrivers/testwire"
	"testing"
	"time"
)

func TestFixtureEchoAndBoundedOwnedClose(t *testing.T) {
	s := testwire.Listen(t, func(c net.Conn) { defer c.Close(); io.Copy(c, c) })
	if s.Port() == 0 {
		t.Fatal("no allocated port")
	}
	c, e := (&net.Dialer{}).DialContext(context.Background(), "tcp", s.Address())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Write([]byte("fixture")); e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 7)
	if _, e = io.ReadFull(c, b); e != nil || string(b) != "fixture" {
		t.Fatal(string(b), e)
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("fixture client retained afterclose")
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
}
func TestPrivateGeneratedTLSCertVerifiesFixtureName(t *testing.T) {
	cert, roots := testwire.Certificate(t, "fixture.invalid")
	s := testwire.Listen(t, func(c net.Conn) {
		defer c.Close()
		server := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
		if e := server.Handshake(); e != nil {
			return
		}
		server.Write([]byte("x"))
	})
	raw, e := net.Dial("tcp", s.Address())
	if e != nil {
		t.Fatal(e)
	}
	client := tls.Client(raw, &tls.Config{RootCAs: roots, ServerName: "fixture.invalid", MinVersion: tls.VersionTLS12})
	defer client.Close()
	b := make([]byte, 1)
	if _, e = io.ReadFull(client, b); e != nil || string(b) != "x" {
		t.Fatal(string(b), e)
	}
}
