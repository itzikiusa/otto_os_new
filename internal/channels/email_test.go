package channels

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"otto/internal/core"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSourceGmailBuildPlainTextAndMultipartWithoutCredential(t *testing.T) {
	s := NewGmailSender("me@gmail.com", "synthetic-app-password")
	m, e := s.build("dest@example.com", "Subj", "hello")
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range []string{"From: me@gmail.com", "To: dest@example.com", "Subject: Subj"} {
		if !strings.Contains(string(m.Bytes), x) {
			t.Fatal(string(m.Bytes))
		}
	}
	if strings.Contains(string(m.Bytes), s.AppPassword) {
		t.Fatal("password serialized")
	}
	content := []byte("# Title\n\nReviewed: 1\n")
	m, e = s.buildWithAttachment("dest@example.com", "Report", "summary body", "report.md", content)
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range []string{"report.md", "summary body", "multipart/mixed"} {
		if !strings.Contains(string(m.Bytes), x) {
			t.Fatal(x, string(m.Bytes))
		}
	}
	if strings.Contains(string(m.Bytes), s.AppPassword) {
		t.Fatal("password serialized")
	}
	msg, e := mail.ReadMessage(strings.NewReader(string(m.Bytes)))
	if e != nil {
		t.Fatal(e)
	}
	_, params, e := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if e != nil {
		t.Fatal(e)
	}
	parts := multipart.NewReader(msg.Body, params["boundary"])
	body, e := parts.NextPart()
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(body)
	if strings.TrimSuffix(string(b), "\r\n") != "summary body" {
		t.Fatal(string(b))
	}
	attachment, e := parts.NextPart()
	if e != nil {
		t.Fatal(e)
	}
	var decoded io.Reader = attachment
	if attachment.Header.Get("Content-Transfer-Encoding") == "base64" {
		decoded = base64.NewDecoder(base64.StdEncoding, attachment)
	}
	b, _ = io.ReadAll(decoded)
	if string(b) != string(content) || attachment.FileName() != "report.md" {
		t.Fatal(string(b), attachment.Header)
	}
}
func TestSourceGmailRejectsMalformedMailboxAndBuildsTransportWithoutNetwork(t *testing.T) {
	for _, sender := range []bool{false, true} {
		from, to := "me@gmail.com", "dest@example.com"
		if sender {
			from = "not-an-email"
		} else {
			to = "not-an-email"
		}
		_, e := NewGmailSender(from, "private").build(to, "s", "b")
		var v core.Error
		if !errors.As(e, &v) || v.Kind != core.Invalid {
			t.Fatal(e)
		}
	}
	target, e := NewGmailSender("me@gmail.com", "private").transport()
	if e != nil || target.Address != "smtp.gmail.com:587" || target.Host != "smtp.gmail.com" || target.TLS.InsecureSkipVerify || target.TLS.MinVersion < tls.VersionTLS12 {
		t.Fatal(target, e)
	}
}
func TestGmailSourceMailboxGrammarBoundaries(t *testing.T) {
	for _, v := range []struct{ in, want string }{{" me@gmail.com ", "me@gmail.com"}, {`Name Here <me@gmail.com>`, "me@gmail.com"}, {`"me"@gmail.com`, "me@gmail.com"}, {"me@local", "me@local"}, {"me@foo_bar.example", "me@foo_bar.example"}} {
		m, e := parseSourceMailbox(v.in)
		if e != nil || m.Address != v.want {
			t.Fatal(v, m, e)
		}
	}
	for _, s := range []string{"me(comment)@gmail.com", "me@[127.0.0.1]", `"with space"@gmail.com`, strings.Repeat("a", 65) + "@gmail.com", "me@-invalid.example"} {
		if _, e := parseSourceMailbox(s); e == nil {
			t.Fatal("source malformed accepted", s)
		}
	}
}

type smtpFixture struct {
	address  string
	tls      *tls.Config
	messages chan string
	mu       sync.Mutex
	commands []string
	listener net.Listener
	wg       sync.WaitGroup
}

func privateSMTP(t *testing.T, startTLS bool, connections int) *smtpFixture {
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
	f := &smtpFixture{address: listener.Addr().String(), tls: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}, messages: make(chan string, connections), listener: listener}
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
func (f *smtpFixture) serve(t *testing.T, conn net.Conn, startTLS bool, cert tls.Certificate) {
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
func TestGmailActualPrivateSTARTTLSAuthAttachmentAndVerifySelfSend(t *testing.T) {
	f := privateSMTP(t, true, 2)
	s := gmailAt("me@gmail.com", "synthetic-app-password", f.address, "example.com", f.tls)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if e := s.SendWithAttachment(ctx, "dest@example.com", "Report", "private summary", "report.md", []byte("# private report\n")); e != nil {
		t.Fatal(e)
	}
	if e := s.Verify(ctx); e != nil {
		t.Fatal(e)
	}
	first, second := <-f.messages, <-f.messages
	if !strings.Contains(first, "multipart/mixed") || !strings.Contains(first, "report.md") || !strings.Contains(second, "To: me@gmail.com") || !strings.Contains(second, "Subject: Otto email sender verified") || strings.Contains(first, s.AppPassword) || strings.Contains(second, s.AppPassword) {
		t.Fatal("incorrect message semantics")
	}
}
func TestGmailActualPrivateMissingSTARTTLSRefusesBeforeCredentials(t *testing.T) {
	f := privateSMTP(t, false, 1)
	s := gmailAt("me@gmail.com", "synthetic-app-password", f.address, "example.com", f.tls)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	e := s.Send(ctx, "dest@example.com", "s", "b")
	if e == nil || !strings.Contains(e.Error(), "STARTTLS") {
		t.Fatal(e)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, line := range f.commands {
		if strings.HasPrefix(line, "AUTH ") {
			t.Fatal("credentials sent without TLS")
		}
	}
}
func TestGmailCancellationBeforeDialHasNoEffect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e := NewGmailSender("me@gmail.com", "synthetic-app-password").Send(ctx, "dest@example.com", "s", "b")
	if !errors.Is(e, context.Canceled) {
		t.Fatal(fmt.Sprint(e))
	}
}

func TestGmailSourceQuotedDisplayNameRetainsFirstFoldingWhitespace(t *testing.T) {
	m, e := parseSourceMailbox("\"Name\tHere\" <me@gmail.com>")
	if e != nil || m.Name != "Name\tHere" {
		t.Fatal(m, e)
	}
}
func TestGmailSourceDependencyTransferEncodingSelection(t *testing.T) {
	for _, v := range []struct {
		s      string
		binary bool
		want   string
	}{{"ascii", false, "7bit"}, {"ascii", true, "7bit"}, {strings.Repeat("a", 76), false, "quoted-printable"}, {"Hello, World! 📬", false, "quoted-printable"}, {"📬📬📬📬", false, "base64"}, {"📬", true, "base64"}} {
		if got := mailEncoding([]byte(v.s), v.binary); got != v.want {
			t.Fatal(v, got)
		}
	}
}

func TestGmailSourceLoginChallengeCapAndNamedChallenges(t *testing.T) {
	a := loginAuth{user: "synthetic-user", password: "synthetic-password"}
	_, _, e := a.Start(nil)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 10; i++ {
		b, e := a.Next([]byte("Username:"), true)
		if e != nil || string(b) != "synthetic-user" {
			t.Fatal(i, e)
		}
	}
	if _, e := a.Next(nil, false); e == nil || !strings.Contains(e.Error(), "Unexpected number of challenges") {
		t.Fatal(e)
	}
}
