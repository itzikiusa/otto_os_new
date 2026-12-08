package sharemanagement

import (
	"context"
	"errors"
	"otto/internal/channels"
	"otto/internal/core"
	"otto/internal/secrets"
	"otto/internal/state"
	"sync"
)

// OTPMailer owns delivery admission/cancellation, borrowing the selected state,
// shared credential facade and immutable SMTP factory. Construction does no IO.
// The host closes it after auth HTTP drains and before these borrowed owners.
type OTPMailer struct {
	ctx        context.Context
	cancel     context.CancelFunc
	store      *state.Store
	secrets    secrets.SecretStore
	transports *channels.Transports
	mu         sync.Mutex
	closed     bool
	requests   sync.WaitGroup
}

func NewOTPMailer(parent context.Context, store *state.Store, secretStore secrets.SecretStore, transports *channels.Transports) (*OTPMailer, error) {
	if parent == nil || store == nil || store.Reader == nil || store.Writer == nil || isNil(secretStore) || !transports.Ready() {
		return nil, errors.New("OTP mailer requires lifecycle, selected state, shared secrets and SMTP factory")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	return &OTPMailer{ctx: ctx, cancel: cancel, store: store, secrets: secretStore, transports: transports}, nil
}
func (m *OTPMailer) UsesStore(store *state.Store) bool {
	return m != nil && store != nil && m.store == store
}
func (m *OTPMailer) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.requests.Wait()
}
func (m *OTPMailer) SendOTP(ctx context.Context, user, recipient, otp string) error {
	if m == nil || ctx == nil {
		return errors.New("OTP delivery requires owner and request lifetime")
	}
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return core.Error{Kind: core.Upstream, Detail: "OTP mailer is closed"}
	}
	m.requests.Add(1)
	m.mu.Unlock()
	defer m.requests.Done()
	own, cancel := context.WithCancel(ctx)
	interrupted := make(chan struct{})
	stop := context.AfterFunc(m.ctx, func() { defer close(interrupted); cancel() })
	defer func() {
		if !stop() {
			<-interrupted
		}
		cancel()
	}()
	if e := own.Err(); e != nil {
		return e
	}
	from, password, e := resolveVerifiedSender(own, m.store, m.secrets, user)
	if e != nil {
		return e
	}
	if e = own.Err(); e != nil {
		return e
	}
	if e = m.transports.Gmail(from, password).Send(own, recipient, "Your Otto access code", otpBody(otp, "")); e != nil {
		return core.Error{Kind: core.Upstream, Detail: "failed to re-email the access code to " + recipient + ": " + e.Error()}
	}
	return nil
}

// Keep domain kinds from selected secret backends when adapting to core HTTP.
func credentialError(e error) error {
	if e == nil {
		return nil
	}
	var value core.Error
	var pointer *core.Error
	if errors.As(e, &value) || (errors.As(e, &pointer) && pointer != nil) {
		return e
	}
	kind := core.Internal
	switch {
	case errors.Is(e, secrets.ErrLocked):
		kind = core.Upstream
	case errors.Is(e, secrets.ErrMissing), errors.Is(e, secrets.ErrConflict):
		kind = core.Conflict
	case errors.Is(e, secrets.ErrInvalid):
		kind = core.Invalid
	}
	return core.Error{Kind: kind, Detail: e.Error()}
}
