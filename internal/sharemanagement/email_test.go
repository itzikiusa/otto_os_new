package sharemanagement

import (
	"context"
	"encoding/json"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/chronotime"
	"strings"
	"testing"
)

func TestSourceEmailSenderReverifyWithoutSenderOrSecret(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	if _, e := f.s.VerifyEmailSender(ctx, f.owner); e == nil || !strings.Contains(e.Error(), "no email sender is configured") {
		t.Fatal(e)
	}
	repo := channelsrepo.NewEmailSendersRepo(f.store)
	if e := repo.Upsert(ctx, f.owner.ID, "me@gmail.com", "email-sender-"+f.owner.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := f.s.VerifyEmailSender(ctx, f.owner); e == nil || !strings.Contains(e.Error(), "stored App Password is missing") {
		t.Fatal(e)
	}
	row, e := repo.Get(ctx, f.owner.ID)
	if e != nil || row.VerifiedAt != nil {
		t.Fatal(row, e)
	}
}
func TestEmailSenderActualSMTPAndSourceAudit(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	peer := sharePrivateSMTP(t, true, 2)
	options := f.s.o
	options.Transports = channels.NewTransports(channels.TransportOptions{SMTPAddress: peer.address, SMTPHost: "example.com", SMTPTLS: peer.tls})
	s, e := New(options)
	if e != nil {
		t.Fatal(e)
	}
	absent, e := s.GetEmailSender(ctx, f.owner)
	raw, _ := json.Marshal(absent)
	if e != nil || string(raw) != `{"verified":false}` {
		t.Fatal(string(raw), e)
	}
	got, e := s.SetEmailSender(ctx, f.owner, SetEmailSenderRequest{GmailAddress: "  me@gmail.com  ", AppPassword: "synthetic-app-password"})
	if e != nil || !got.Verified || got.GmailAddress == nil || *got.GmailAddress != "me@gmail.com" {
		t.Fatal(got, e)
	}
	<-peer.messages
	secret, ok, e := options.Secrets.Get("email-sender-" + f.owner.ID)
	if e != nil || !ok || secret != "synthetic-app-password" {
		t.Fatal("fixed private secret ref not stored", e)
	}
	var auditNull int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action IN ('email_sender.set','email_sender.verified') AND detail IS NULL`).Scan(&auditNull); e != nil || auditNull != 2 {
		t.Fatal(auditNull, e)
	}
	if _, e = s.VerifyEmailSender(ctx, f.owner); e != nil {
		t.Fatal(e)
	}
	<-peer.messages
	var detail string
	if e = f.store.Reader.QueryRow(`SELECT detail FROM audit_log WHERE action='email_sender.verified' AND detail IS NOT NULL`).Scan(&detail); e != nil || detail != `"re-verify"` {
		t.Fatal(detail, e)
	}
}
func TestEmailSenderSourceWriteOrderAndFailedReverifyKeepsTimestamp(t *testing.T) {
	f := newShareFixture(t)
	ctx := context.Background()
	if _, e := f.store.Writer.Exec(`CREATE TRIGGER reject_email_fixture BEFORE INSERT ON email_senders BEGIN SELECT RAISE(ABORT,'owned fixture'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e := f.s.SetEmailSender(ctx, f.owner, SetEmailSenderRequest{GmailAddress: "me@gmail.com", AppPassword: "synthetic-app-password"}); e == nil {
		t.Fatal("expected owned DB failure")
	}
	if got, ok, e := f.s.o.Secrets.Get("email-sender-" + f.owner.ID); e != nil || !ok || got != "synthetic-app-password" {
		t.Fatal("secret must precede DB write", e)
	}
	if _, e := f.store.Writer.Exec(`DROP TRIGGER reject_email_fixture`); e != nil {
		t.Fatal(e)
	}
	repo := channelsrepo.NewEmailSendersRepo(f.store)
	if e := repo.Upsert(ctx, f.owner.ID, "me@gmail.com", "email-sender-"+f.owner.ID); e != nil {
		t.Fatal(e)
	}
	at := chronotime.Now()
	if e := repo.SetVerified(ctx, f.owner.ID, at); e != nil {
		t.Fatal(e)
	}
	if _, e := f.s.VerifyEmailSender(ctx, f.owner); e == nil || !strings.Contains(e.Error(), "App Password may have been revoked") {
		t.Fatal(e)
	}
	row, e := repo.Get(ctx, f.owner.ID)
	if e != nil || row.VerifiedAt == nil || row.VerifiedAt.Unix() != at.Unix() {
		t.Fatal("source failed reverify retains timestamp", row, e)
	}
}
func TestEmailSenderSourceDTO(t *testing.T) {
	for _, raw := range []string{`{}`, `{"gmail_address":"a"}`, `{"gmail_address":4,"app_password":"p"}`, `{"gmail_address":"a","gmail_address":"b","app_password":"p"}`} {
		var req SetEmailSenderRequest
		if e := json.Unmarshal([]byte(raw), &req); e == nil {
			t.Fatal(raw)
		}
	}
	var req SetEmailSenderRequest
	if e := json.Unmarshal([]byte(`[" a "," p "]`), &req); e != nil || req.AppPassword != " p " {
		t.Fatal(req, e)
	}
}
