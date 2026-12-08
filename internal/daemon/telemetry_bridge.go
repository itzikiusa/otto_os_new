package daemon

import (
	"context"
	"errors"

	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
)

func telemetryUnavailable() error {
	return errors.New("native telemetry is unavailable outside the published owned desktop lifetime")
}

// TelemetryInspector exposes only the exact identity inspector of this ready
// native-enabled server. Headless services do not claim a native host boundary.
func (s *Server) TelemetryInspector() (*processidentity.Inspector, error) {
	r, e := s.nativeTelemetryRuntime()
	if e != nil {
		return nil, e
	}
	return r.inspector, nil
}
func (s *Server) nativeTelemetryRuntime() (*telemetryRuntime, error) {
	if s == nil {
		return nil, telemetryUnavailable()
	}
	s.mu.RLock()
	r, enabled, ready := s.telemetry, s.options.NativeTelemetry, s.ready
	s.mu.RUnlock()
	if !enabled || r == nil || ready == nil {
		return nil, telemetryUnavailable()
	}
	select {
	case <-ready:
	default:
		return nil, telemetryUnavailable()
	}
	r.mu.Lock()
	closed := r.closed || r.ctx == nil || r.ctx.Err() != nil || r.service == nil || r.inspector == nil
	r.mu.Unlock()
	if closed {
		return nil, telemetryUnavailable()
	}
	return r, nil
}
func (s *Server) RegisterTelemetryHost(ctx context.Context, receipt *hostreceipt.Receipt) (hostreceipt.Registration, error) {
	r, e := s.nativeTelemetryRuntime()
	if e != nil {
		return nil, e
	}
	registration, e := r.service.RegisterDesktopHost(ctx, receipt)
	if registration == nil {
		// A nil concrete pointer must remain a nil ownership interface.
		return s.publishTelemetryRegistration(ctx, r, nil, e)
	}
	return s.publishTelemetryRegistration(ctx, r, registration, e)
}

// No Server mutex is held while validating native identity, sampling a cohort,
// or joining a stale registration. A nonjoined partial owner remains reachable.
func (s *Server) publishTelemetryRegistration(ctx context.Context, r *telemetryRuntime, registration hostreceipt.Registration, registrationErr error) (hostreceipt.Registration, error) {
	s.mu.RLock()
	current := s.telemetry == r
	s.mu.RUnlock()
	r.mu.Lock()
	live := !r.closed && r.ctx != nil && r.ctx.Err() == nil
	r.mu.Unlock()
	if current && live && ctx.Err() == nil {
		return registration, registrationErr
	}
	if registration != nil {
		cleanupErr := registration.Close(context.Background())
		if !registration.ShutdownComplete() {
			return registration, errors.Join(registrationErr, cleanupErr, telemetryUnavailable())
		}
		return nil, errors.Join(registrationErr, cleanupErr, telemetryUnavailable())
	}
	return nil, errors.Join(registrationErr, telemetryUnavailable())
}
