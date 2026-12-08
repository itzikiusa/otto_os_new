package sharemanagement

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"otto/internal/auth"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/chronotime"
	"otto/internal/settings"
	"strings"
	"testing"
	"time"
)

func shareVerifiedSender(t *testing.T, f *shareFixture) {
	t.Helper()
	ctx := context.Background()
	key := "email-sender-" + f.owner.ID
	if e := f.s.o.Secrets.Put(key, "synthetic-app-password"); e != nil {
		t.Fatal(e)
	}
	repo := channelsrepo.NewEmailSendersRepo(f.store)
	if e := repo.Upsert(ctx, f.owner.ID, "me@gmail.com", key); e != nil {
		t.Fatal(e)
	}
	if e := repo.SetVerified(ctx, f.owner.ID, chronotime.Now()); e != nil {
		t.Fatal(e)
	}
}
func shareMailBody(t *testing.T, raw string) (string, mail.Header) {
	t.Helper()
	// SMTP DATA terminates the final line with CRLF; ReadDotBytes converts
	// that framing newline to LF. These source bodies have no trailing newline.
	m, e := mail.ReadMessage(strings.NewReader(strings.TrimSuffix(raw, "\n")))
	if e != nil {
		t.Fatal(e)
	}
	var reader io.Reader = m.Body
	switch m.Header.Get("Content-Transfer-Encoding") {
	case "base64":
		reader = base64.NewDecoder(base64.StdEncoding, m.Body)
	case "quoted-printable":
		reader = quotedprintable.NewReader(m.Body)
	}
	b, e := io.ReadAll(reader)
	if e != nil {
		t.Fatal(e)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n"), m.Header
}
func TestShareOTPActualPrivateSMTPMintPendingAndVerifiedOwnerMailer(t *testing.T) {
	f := newShareFixture(t)
	shareVerifiedSender(t, f)
	ctx := context.Background()
	peer := sharePrivateSMTP(t, true, 2)
	factory := channels.NewTransports(channels.TransportOptions{SMTPAddress: peer.address, SMTPHost: "example.com", SMTPTLS: peer.tls})
	options := f.s.o
	options.Transports = factory
	s, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	if e = settings.New(f.store).Put(ctx, "share_base_url", json.RawMessage(`"https://otto.example.invalid"`)); e != nil {
		t.Fatal(e)
	}
	recipient := "recipient@example.invalid"
	result, e := s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost:7700", CreateShareRequest{Role: "viewer", RecipientEmail: &recipient})
	if e != nil {
		t.Fatal(e)
	}
	body, header := shareMailBody(t, <-peer.messages)
	if result.Info.SessionID != f.session.ID {
		t.Fatal(result.Info)
	}
	if result.URL != "https://otto.example.invalid/#/s/"+f.session.ID+"/"+result.Token {
		t.Fatal("source ready-to-open invitation link", result.URL)
	}
	to, parseErr := mail.ParseAddress(header.Get("To"))
	if parseErr != nil || to.Address != recipient {
		t.Fatal("locked recipient", header.Get("To"), parseErr)
	}
	if len(peer.messages) != 0 {
		t.Fatal("mint sends exactly one message")
	}
	if header.Get("Subject") != "Your Otto access code" || !strings.Contains(body, "Open: "+result.URL) {
		t.Fatal("source subject/link missing")
	}
	_, code, ok := strings.Cut(body, "Access code: ")
	if !ok || len(code) < 6 {
		t.Fatal("source code body")
	}
	code = code[:6]
	if body != otpBody(code, result.URL) {
		t.Fatal("source invitation body differs")
	}
	a, e := auth.New(f.store).Authenticate(ctx, result.Token)
	if e != nil || a.Scope == nil || !a.Scope.OTPPending {
		t.Fatal(a, e)
	}
	if valid, e := auth.New(f.store).VerifyShareOTP(ctx, result.Token, code); e != nil || !valid {
		t.Fatal("actual captured code did not verify", e)
	}
	owner, e := NewOTPMailer(ctx, f.store, options.Secrets, factory)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	if !owner.UsesStore(f.store) {
		t.Fatal("wrong selected store")
	}
	if e = owner.SendOTP(ctx, f.owner.ID, recipient, "654321"); e != nil {
		t.Fatal(e)
	}
	body, header = shareMailBody(t, <-peer.messages)
	if header.Get("Subject") != "Your Otto access code" || body != otpBody("654321", "") {
		t.Fatal("source code-only re-email body differs")
	}
	owner.Close()
	if e = owner.SendOTP(ctx, f.owner.ID, recipient, "654321"); e == nil {
		t.Fatal("closed mailer admitted send")
	}
}
func TestSourceShareOTPMintRevokesOnActualSMTPDeliveryFailure(t *testing.T) {
	f := newShareFixture(t)
	shareVerifiedSender(t, f)
	ctx := context.Background()
	if e := settings.New(f.store).Put(ctx, "share_base_url", json.RawMessage(`"https://otto.example.invalid"`)); e != nil {
		t.Fatal(e)
	}
	recipient := "recipient@example.invalid"
	if _, e := f.s.Mint(ctx, auth.Context{RealUser: f.owner, EffectiveUser: f.owner}, f.session.ID, "localhost", CreateShareRequest{Role: "editor", RecipientEmail: &recipient}); e == nil || !strings.Contains(e.Error(), "failed to email the access code to recipient@example.invalid") {
		t.Fatal(e)
	}
	var count, revoked int
	if e := f.store.Reader.QueryRow(`SELECT count(*),sum(revoked) FROM auth_sessions WHERE kind='share'`).Scan(&count, &revoked); e != nil || count != 1 || revoked != 1 {
		t.Fatal(count, revoked, e)
	}
	if rows, e := auth.New(f.store).ListSharesForSession(ctx, f.session.ID); e != nil || len(rows) != 0 {
		t.Fatal("source delivery failure leaves no live listed share", rows, e)
	}
	if e := f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action='share.mint'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("failed delivery audited as successful mint", count, e)
	}
}

func TestShareOTPMailerCloseCancelsActualSMTPSocketAndJoins(t *testing.T) {
	f := newShareFixture(t)
	shareVerifiedSender(t, f)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	entered, done := make(chan struct{}), make(chan struct{})
	defer listener.Close()
	go func() {
		defer close(done)
		conn, e := listener.Accept()
		if e != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		peer := textproto.NewConn(conn)
		_ = peer.PrintfLine("220 private fixture")
		if _, e = peer.ReadLine(); e != nil {
			return
		}
		close(entered)
		_, _ = peer.ReadLine()
	}()
	factory := channels.NewTransports(channels.TransportOptions{SMTPAddress: listener.Addr().String(), SMTPHost: "example.com"})
	owner, e := NewOTPMailer(context.Background(), f.store, f.s.o.Secrets, factory)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	sent := make(chan error, 1)
	go func() { sent <- owner.SendOTP(context.Background(), f.owner.ID, "recipient@example.invalid", "123456") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("actual SMTP did not enter EHLO")
	}
	closed := make(chan struct{})
	go func() { owner.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("owned SMTP cancellation did not join")
	}
	if e := <-sent; e == nil {
		t.Fatal("aborted SMTP succeeded")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("actual private socket remains open")
	}
	if e = f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	if _, _, e = f.s.o.Secrets.Get("email-sender-" + f.owner.ID); e != nil {
		t.Fatal("borrowed credentials closed", e)
	}
}
