package channelsrepo

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/chronotime"
	"otto/internal/state"
)

// EmailSender is internal delivery metadata. SecretRef is an opaque lookup key;
// the actual Gmail app password never enters this repository.
type EmailSender struct {
	UserID, GmailAddress, SecretRef string
	VerifiedAt                      *chronotime.Time
}
type EmailSendersRepo struct{ store *state.Store }

func NewEmailSendersRepo(s *state.Store) *EmailSendersRepo { return &EmailSendersRepo{s} }
func (r *EmailSendersRepo) Upsert(ctx context.Context, user, address, secretRef string) error {
	_, e := r.store.Writer.ExecContext(ctx, `INSERT INTO email_senders(user_id,gmail_address,secret_ref,verified_at) VALUES(?,?,?,NULL) ON CONFLICT(user_id) DO UPDATE SET gmail_address=excluded.gmail_address,secret_ref=excluded.secret_ref,verified_at=NULL`, user, address, secretRef)
	return dbError("email_senders.upsert", e)
}
func (r *EmailSendersRepo) Get(ctx context.Context, user string) (*EmailSender, error) {
	var v EmailSender
	var verified *int64
	e := r.store.Reader.QueryRowContext(ctx, `SELECT user_id,gmail_address,secret_ref,verified_at FROM email_senders WHERE user_id=?`, user).Scan(&v.UserID, &v.GmailAddress, &v.SecretRef, &verified)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, dbError("email_senders.get", e)
	}
	if verified != nil {
		if at, e := chronotime.FromUnix(*verified, 0); e == nil {
			v.VerifiedAt = &at
		}
	}
	return &v, nil
}
func (r *EmailSendersRepo) SetVerified(ctx context.Context, user string, at chronotime.Time) error {
	_, e := r.store.Writer.ExecContext(ctx, `UPDATE email_senders SET verified_at=? WHERE user_id=?`, at.Unix(), user)
	return dbError("email_senders.set_verified", e)
}
