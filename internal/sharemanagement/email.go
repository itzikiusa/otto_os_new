package sharemanagement

import (
	"context"
	"encoding/json"
	"otto/internal/channelsrepo"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/serdejson"
	"strings"
)

type SetEmailSenderRequest struct {
	GmailAddress string `json:"gmail_address"`
	AppPassword  string `json:"app_password"`
}
type EmailSenderResponse struct {
	GmailAddress *string `json:"gmail_address,omitempty"`
	Verified     bool    `json:"verified"`
}

var setEmailSenderSchema = serdejson.Schema{Name: "SetEmailSenderReq", Fields: []serdejson.Field{
	{Name: "gmail_address", Kind: serdejson.String, Required: true},
	{Name: "app_password", Kind: serdejson.String, Required: true},
}}

func (v *SetEmailSenderRequest) UnmarshalJSON(raw []byte) error {
	fields, e := serdejson.Parse(raw, setEmailSenderSchema)
	if e != nil {
		return e
	}
	var next SetEmailSenderRequest
	if e := json.Unmarshal(fields["gmail_address"], &next.GmailAddress); e != nil {
		return e
	}
	if e := json.Unmarshal(fields["app_password"], &next.AppPassword); e != nil {
		return e
	}
	*v = next
	return nil
}
func (s *Service) GetEmailSender(ctx context.Context, user identity.User) (EmailSenderResponse, error) {
	row, e := channelsrepo.NewEmailSendersRepo(s.o.Store).Get(ctx, user.ID)
	if e != nil {
		return EmailSenderResponse{}, e
	}
	if row == nil {
		return EmailSenderResponse{}, nil
	}
	return EmailSenderResponse{&row.GmailAddress, row.VerifiedAt != nil}, nil
}
func (s *Service) SetEmailSender(ctx context.Context, user identity.User, req SetEmailSenderRequest) (EmailSenderResponse, error) {
	address := strings.TrimSpace(req.GmailAddress)
	if address == "" {
		return EmailSenderResponse{}, core.Error{Kind: core.Invalid, Detail: "gmail_address is required"}
	}
	if req.AppPassword == "" {
		return EmailSenderResponse{}, core.Error{Kind: core.Invalid, Detail: "app_password is required"}
	}
	ref := "email-sender-" + user.ID
	if e := s.o.Secrets.Put(ref, req.AppPassword); e != nil {
		return EmailSenderResponse{}, credentialError(e)
	}
	repo := channelsrepo.NewEmailSendersRepo(s.o.Store)
	if e := repo.Upsert(ctx, user.ID, address, ref); e != nil {
		return EmailSenderResponse{}, e
	}
	s.record(ctx, user.ID, "email_sender.set", &address, nil)
	if e := s.o.Transports.Gmail(address, req.AppPassword).Verify(ctx); e != nil {
		return EmailSenderResponse{}, core.Error{Kind: core.Upstream, Detail: "Gmail SMTP verification failed — check the address and the 16-char App Password (2-Step Verification required): " + e.Error()}
	}
	if e := repo.SetVerified(ctx, user.ID, chronotime.Now()); e != nil {
		return EmailSenderResponse{}, e
	}
	s.record(ctx, user.ID, "email_sender.verified", &address, nil)
	return EmailSenderResponse{&address, true}, nil
}
func (s *Service) VerifyEmailSender(ctx context.Context, user identity.User) (EmailSenderResponse, error) {
	repo := channelsrepo.NewEmailSendersRepo(s.o.Store)
	row, e := repo.Get(ctx, user.ID)
	if e != nil {
		return EmailSenderResponse{}, e
	}
	if row == nil {
		return EmailSenderResponse{}, core.Error{Kind: core.Invalid, Detail: "no email sender is configured — set one up first"}
	}
	password, ok, e := s.o.Secrets.Get(row.SecretRef)
	if e != nil {
		return EmailSenderResponse{}, credentialError(e)
	}
	if !ok || password == "" {
		return EmailSenderResponse{}, core.Error{Kind: core.Invalid, Detail: "the stored App Password is missing — re-enter it with Replace…"}
	}
	if e := s.o.Transports.Gmail(row.GmailAddress, password).Verify(ctx); e != nil {
		return EmailSenderResponse{}, core.Error{Kind: core.Upstream, Detail: "Gmail SMTP verification failed — the App Password may have been revoked: " + e.Error()}
	}
	// Source retains a previously verified timestamp if the SMTP check above fails.
	if e := repo.SetVerified(ctx, user.ID, chronotime.Now()); e != nil {
		return EmailSenderResponse{}, e
	}
	s.record(ctx, user.ID, "email_sender.verified", &row.GmailAddress, "re-verify")
	return EmailSenderResponse{&row.GmailAddress, true}, nil
}
