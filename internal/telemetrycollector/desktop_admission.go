//go:build darwin || linux

package telemetrycollector

import (
	"context"
	"errors"
	"otto/internal/desktopipc"
)

// AdmitDesktopPeer is the concrete authority transaction for the installed
// listener: actual collector admission precedes the distinct wire ready frame.
// It owns and joins partial cleanup even when the requesting context canceled.
// Success transfers the returned registration to root's connection owner; it
// neither enables telemetry consent nor authenticates a user/session API token.
func (s *Service) AdmitDesktopPeer(ctx context.Context, pending *desktopipc.PendingPeer) (*DesktopRegistration, error) {
	var registration *DesktopRegistration
	var err error
	if s == nil || ctx == nil || pending == nil {
		err = errors.New("desktop admission requires actual service, context and pending peer")
	} else {
		owned, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		stop := context.AfterFunc(s.stopContext, func() { defer close(done); cancel() })
		defer func() {
			if !stop() {
				<-done
			}
			cancel()
		}()
		registration, err = s.RegisterDesktopPeer(owned, pending.Peer())
		if err == nil {
			if registration == nil || !registration.valid() {
				err = errors.New("desktop collector admission was revoked")
			} else {
				err = pending.ConfirmAdmission(owned)
			}
		}
	}
	if err == nil {
		return registration, nil
	}
	// Cleanup has its own owned lifetime; caller cancellation cannot skip tokenless
	// connection retirement, scope revocation, admitted samples or pending joins.
	cleanup, cancel := context.WithCancel(context.Background())
	defer cancel()
	var registrationErr error
	if registration != nil {
		registrationErr = registration.Close(cleanup)
	}
	return nil, errors.Join(err, registrationErr, pending.Close(cleanup))
}
