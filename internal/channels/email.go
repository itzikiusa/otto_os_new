package channels

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"otto/internal/core"
	"strings"
	"time"
)

type GmailSender struct {
	FromAddress, AppPassword string
	target                   *smtpTarget
}
type smtpTarget struct {
	Address, Host string
	TLS           *tls.Config
}
type mailMessage struct {
	Bytes    []byte
	From, To string
}

func NewGmailSender(from, password string) *GmailSender {
	return &GmailSender{FromAddress: from, AppPassword: password}
}
func gmailAt(from, password, address, host string, config *tls.Config) *GmailSender {
	return &GmailSender{from, password, &smtpTarget{address, host, config.Clone()}}
}
func (s *GmailSender) transport() (smtpTarget, error) {
	if s.target != nil {
		return smtpTarget{s.target.Address, s.target.Host, s.target.TLS.Clone()}, nil
	}
	return smtpTarget{"smtp.gmail.com:587", "smtp.gmail.com", &tls.Config{ServerName: "smtp.gmail.com", MinVersion: tls.VersionTLS12}}, nil
}
func invalidEmail(label string, e error) error {
	return core.Error{Kind: core.Invalid, Detail: label + ": " + e.Error()}
}
func (s *GmailSender) mailboxes(to string) (mail.Address, mail.Address, error) {
	from, e := parseSourceMailbox(s.FromAddress)
	if e != nil {
		return mail.Address{}, mail.Address{}, invalidEmail("invalid sender address '"+s.FromAddress+"'", e)
	}
	recipient, e := parseSourceMailbox(to)
	if e != nil {
		return mail.Address{}, mail.Address{}, invalidEmail("invalid recipient address '"+to+"'", e)
	}
	return from, recipient, nil
}
func headerMailbox(a mail.Address) string {
	if a.Name == "" {
		return a.Address
	}
	return a.String()
}
func mailCRLF(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' && (i == 0 || s[i-1] != '\r') {
			out.WriteByte('\r')
		}
		out.WriteByte(s[i])
	}
	return out.String()
}
func mailEncoding(b []byte, binary bool) string {
	ascii := true
	for _, c := range b {
		if c >= 128 {
			ascii = false
			break
		}
	}
	if !ascii && binary {
		return "base64"
	}
	last := 0
	long := false
	for i, c := range b {
		if c == '\n' {
			if i-last >= 76 {
				long = true
			}
			last = i
		}
	}
	long = long || len(b)-last >= 76
	if ascii && !long {
		return "7bit"
	}
	escaped := 0
	for _, c := range b {
		if !(c == '\t' || c >= ' ' && c <= '~') {
			escaped++
		}
	}
	if escaped <= len(b)/3 {
		return "quoted-printable"
	}
	return "base64"
}
func encodeMailBody(b []byte, encoding string) []byte {
	switch encoding {
	case "base64":
		var out strings.Builder
		for i := 0; i < len(b); i += 57 {
			if i > 0 {
				out.WriteString("\r\n")
			}
			out.WriteString(base64.StdEncoding.EncodeToString(b[i:min(i+57, len(b))]))
		}
		return []byte(out.String())
	case "quoted-printable":
		var out bytes.Buffer
		w := quotedprintable.NewWriter(&out)
		_, _ = w.Write(b)
		_ = w.Close()
		return out.Bytes()
	default:
		return b
	}
}
func mailHeaders(from, to mail.Address, subject string) string {
	return "From: " + headerMailbox(from) + "\r\nTo: " + headerMailbox(to) + "\r\nSubject: " + mime.BEncoding.Encode("utf-8", subject) + "\r\nDate: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\nMIME-Version: 1.0\r\n"
}
func (s *GmailSender) build(to, subject, body string) (mailMessage, error) {
	from, recipient, e := s.mailboxes(to)
	if e != nil {
		return mailMessage{}, e
	}
	encoding := mailEncoding([]byte(body), false)
	encoded := encodeMailBody([]byte(mailCRLF(body)), encoding)
	header := mailHeaders(from, recipient, subject) + "Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: " + encoding + "\r\n\r\n"
	return mailMessage{append([]byte(header), encoded...), from.Address, recipient.Address}, nil
}
func (s *GmailSender) buildWithAttachment(to, subject, body, filename string, content []byte) (mailMessage, error) {
	from, recipient, e := s.mailboxes(to)
	if e != nil {
		return mailMessage{}, e
	}
	var out bytes.Buffer
	multi := multipart.NewWriter(&out)
	encoding := mailEncoding([]byte(body), false)
	headers := textproto.MIMEHeader{"Content-Type": []string{"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": []string{encoding}}
	part, e := multi.CreatePart(headers)
	if e != nil {
		return mailMessage{}, invalidEmail("build email with attachment", e)
	}
	_, _ = part.Write(encodeMailBody([]byte(mailCRLF(body)), encoding))
	encoding = mailEncoding(content, true)
	headers = textproto.MIMEHeader{"Content-Type": []string{"text/markdown"}, "Content-Transfer-Encoding": []string{encoding}, "Content-Disposition": []string{mime.FormatMediaType("attachment", map[string]string{"filename": filename})}}
	part, e = multi.CreatePart(headers)
	if e != nil {
		return mailMessage{}, invalidEmail("build email with attachment", e)
	}
	_, _ = part.Write(encodeMailBody(content, encoding))
	_ = multi.Close()
	header := mailHeaders(from, recipient, subject) + "Content-Type: multipart/mixed; boundary=" + multi.Boundary() + "\r\n\r\n"
	return mailMessage{append([]byte(header), out.Bytes()...), from.Address, recipient.Address}, nil
}
func (s *GmailSender) Send(ctx context.Context, to, subject, body string) error {
	message, e := s.build(to, subject, body)
	if e != nil {
		return e
	}
	return s.send(ctx, message, false)
}
func (s *GmailSender) SendWithAttachment(ctx context.Context, to, subject, body, filename string, content []byte) error {
	message, e := s.buildWithAttachment(to, subject, body, filename, content)
	if e != nil {
		return e
	}
	return s.send(ctx, message, true)
}
func (s *GmailSender) Verify(ctx context.Context) error {
	return s.Send(ctx, s.FromAddress, "Otto email sender verified", "This message confirms your Otto email sender (Gmail App Password) is configured correctly.")
}

type loginAuth struct {
	user, password string
	challenges     int
}

func (a *loginAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	a.challenges = 0
	return "LOGIN", nil, nil
}
func (a *loginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if more {
		a.challenges++
	}
	if a.challenges > 10 || !more && a.challenges == 10 {
		return nil, fmt.Errorf("Unexpected number of challenges")
	}
	if !more {
		return nil, nil
	}
	s := strings.ToLower(string(challenge))
	switch s {
	case "user name", "username:", "username", "user name\x00":
		return []byte(a.user), nil
	case "password", "password:", "password\x00":
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("Unrecognized challenge")
}
func (s *GmailSender) send(ctx context.Context, message mailMessage, attachment bool) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	target, e := s.transport()
	if e != nil {
		return e
	}
	conn, e := (&net.Dialer{Timeout: 60 * time.Second}).DialContext(ctx, "tcp", target.Address)
	if e != nil {
		return s.sendError(e, attachment)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline := func() { _ = conn.SetDeadline(time.Now().Add(60 * time.Second)) }
	deadline()
	client, e := smtp.NewClient(conn, target.Host)
	if e != nil {
		return s.sendError(e, attachment)
	}
	defer client.Close()
	deadline()
	if e = client.Hello("localhost"); e != nil {
		return s.sendError(e, attachment)
	}
	if ok, _ := client.Extension("STARTTLS"); !ok {
		return s.sendError(fmt.Errorf("STARTTLS is not supported on this server"), attachment)
	}
	deadline()
	if e = client.StartTLS(target.TLS); e != nil {
		return s.sendError(e, attachment)
	}
	_, mechanisms := client.Extension("AUTH")
	auths := strings.Fields(mechanisms)
	has := func(name string) bool {
		for _, s := range auths {
			if s == name {
				return true
			}
		}
		return false
	}
	var auth smtp.Auth
	if has("PLAIN") {
		auth = smtp.PlainAuth("", s.FromAddress, s.AppPassword, target.Host)
	} else if has("LOGIN") {
		auth = &loginAuth{user: s.FromAddress, password: s.AppPassword}
	} else {
		return s.sendError(fmt.Errorf("No compatible authentication mechanism was found"), attachment)
	}
	deadline()
	if e = client.Auth(auth); e != nil {
		return s.sendError(e, attachment)
	}
	options := ""
	if !isASCII(message.From) || !isASCII(message.To) {
		if ok, _ := client.Extension("SMTPUTF8"); !ok {
			return s.sendError(fmt.Errorf("Envelope contains non-ascii chars but server does not support SMTPUTF8"), attachment)
		}
		options += " SMTPUTF8"
	}
	if !isASCII(string(message.Bytes)) {
		if ok, _ := client.Extension("8BITMIME"); !ok {
			return s.sendError(fmt.Errorf("Message contains non-ascii chars but server does not support 8BITMIME"), attachment)
		}
		options += " BODY=8BITMIME"
	}
	deadline()
	id, e := client.Text.Cmd("MAIL FROM:<%s>%s", message.From, options)
	if e != nil {
		return s.sendError(e, attachment)
	}
	client.Text.StartResponse(id)
	_, _, e = client.Text.ReadResponse(250)
	client.Text.EndResponse(id)
	if e != nil {
		return s.sendError(e, attachment)
	}
	deadline()
	if e = client.Rcpt(message.To); e != nil {
		return s.sendError(e, attachment)
	}
	deadline()
	writer, e := client.Data()
	if e != nil {
		return s.sendError(e, attachment)
	}
	if _, e = io.Copy(writer, bytes.NewReader(message.Bytes)); e != nil {
		return s.sendError(e, attachment)
	}
	if e = writer.Close(); e != nil {
		return s.sendError(e, attachment)
	}
	deadline()
	_ = client.Quit()
	return nil
}
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}
func (s *GmailSender) sendError(e error, attachment bool) error {
	label := "gmail send"
	if attachment {
		label += " (attachment)"
	}
	return core.Error{Kind: core.Upstream, Detail: label + ": " + e.Error()}
}
