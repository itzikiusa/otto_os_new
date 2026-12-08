package sharemanagement

// Owned wire fixture adapted from channels/email_test.go; actual STARTTLS,
// AUTH and DATA are exercised without any external SMTP account or endpoint.
import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

type shareSMTPFixture struct {
	address  string
	tls      *tls.Config
	messages chan string
	mu       sync.Mutex
	commands []string
	listener net.Listener
	wg       sync.WaitGroup
}

func sharePrivateSMTP(t *testing.T, startTLS bool, connections int) *shareSMTPFixture {
	t.Helper()
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := certServer.TLS.Certificates[0]
	parsed, e := x509.ParseCertificate(cert.Certificate[0])
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	certServer.Close()
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	f := &shareSMTPFixture{address: listener.Addr().String(), tls: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}, messages: make(chan string, connections), listener: listener}
	f.wg.Add(1)
	go func() {
		defer f.wg.Done()
		for i := 0; i < connections; i++ {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			f.serve(t, conn, startTLS, cert)
		}
	}()
	t.Cleanup(func() { listener.Close(); f.wg.Wait() })
	return f
}
func (f *shareSMTPFixture) serve(t *testing.T, conn net.Conn, startTLS bool, cert tls.Certificate) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	reader := textproto.NewReader(bufio.NewReader(conn))
	writer := bufio.NewWriter(conn)
	send := func(s string) { _, _ = writer.WriteString(s + "\r\n"); _ = writer.Flush() }
	read := func() (string, error) {
		line, e := reader.ReadLine()
		if e == nil {
			safe := line
			if strings.HasPrefix(line, "AUTH ") {
				safe = "AUTH [synthetic]"
			}
			f.mu.Lock()
			f.commands = append(f.commands, safe)
			f.mu.Unlock()
		}
		return line, e
	}
	send("220 private fixture ESMTP")
	line, e := read()
	if e != nil {
		return
	}
	if !strings.HasPrefix(line, "EHLO ") {
		t.Error("missing EHLO")
		return
	}
	if !startTLS {
		send("250 private fixture")
		_, _ = read()
		return
	}
	send("250-private fixture\r\n250 STARTTLS")
	line, e = read()
	if e != nil || line != "STARTTLS" {
		t.Error("STARTTLS missing")
		return
	}
	send("220 go ahead")
	secured := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if e := secured.Handshake(); e != nil {
		t.Error(e)
		return
	}
	conn = secured
	reader = textproto.NewReader(bufio.NewReader(conn))
	writer = bufio.NewWriter(conn)
	line, e = read()
	if e != nil || !strings.HasPrefix(line, "EHLO ") {
		t.Error("TLS EHLO missing")
		return
	}
	send("250-private fixture\r\n250 AUTH PLAIN LOGIN")
	line, e = read()
	if e != nil {
		return
	}
	if !strings.HasPrefix(line, "AUTH PLAIN ") {
		t.Error("PLAIN preferred")
		return
	}
	decoded, e := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "AUTH PLAIN "))
	if e != nil || string(decoded) != "\x00me@gmail.com\x00synthetic-app-password" {
		t.Error("unexpected synthetic AUTH")
		return
	}
	send("235 authenticated")
	line, e = read()
	if e != nil || !strings.HasPrefix(line, "MAIL FROM:<me@gmail.com>") {
		t.Error("MAIL FROM missing")
		return
	}
	send("250 sender accepted")
	line, e = read()
	if e != nil || !strings.HasPrefix(line, "RCPT TO:<") {
		t.Error("recipient missing")
		return
	}
	send("250 recipient accepted")
	line, e = read()
	if e != nil || line != "DATA" {
		t.Error("DATA missing")
		return
	}
	send("354 publish")
	b, e := reader.ReadDotBytes()
	if e != nil {
		t.Error(e)
		return
	}
	f.messages <- string(b)
	send("250 queued")
	line, e = read()
	if e == nil && line == "QUIT" {
		send("221 closing")
	}
}
