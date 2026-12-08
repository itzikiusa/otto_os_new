package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"otto/internal/desktop/nativebridge"
	"otto/internal/hostreceipt"
	"otto/internal/processidentity"
)

// TelemetryDaemon is optional on the owned Daemon and is queried after Ready.
// Its inspector and registration must belong to that exact published lifetime.
type TelemetryDaemon interface {
	TelemetryInspector() (*processidentity.Inspector, error)
	RegisterTelemetryHost(context.Context, *hostreceipt.Receipt) (hostreceipt.Registration, error)
}
type telemetryCapture func(context.Context, *nativebridge.Host, *processidentity.Inspector, hostreceipt.Mode) (*hostreceipt.Receipt, error)

// TelemetryLifecycle owns one accepted real native capture and every resulting
// partial registration. It must join before native Host or daemon teardown.
type TelemetryLifecycle struct {
	mu              sync.Mutex
	daemon          TelemetryDaemon
	inspector       *processidentity.Inspector
	capture         telemetryCapture
	ctx             context.Context
	cancel          context.CancelFunc
	started, closed bool
	startDone       chan struct{}
	registration    hostreceipt.Registration
	closeDone       chan struct{}
	closeErr        error
	errorReported   bool
	joined          bool
}

func NewTelemetryLifecycle(parent context.Context, daemon TelemetryDaemon) (*TelemetryLifecycle, error) {
	return newTelemetryLifecycle(parent, daemon, func(ctx context.Context, host *nativebridge.Host, inspector *processidentity.Inspector, mode hostreceipt.Mode) (*hostreceipt.Receipt, error) {
		if host == nil {
			return nil, errors.New("telemetry requires actual native host")
		}
		return host.CaptureTelemetryHost(ctx, inspector, mode)
	})
}

// Private injected capture models only ownership barriers in unit tests. The
// public constructor always calls the actual native Host, never a callback DTO.
func newTelemetryLifecycle(parent context.Context, daemon TelemetryDaemon, capture telemetryCapture) (*TelemetryLifecycle, error) {
	if parent == nil || daemon == nil || capture == nil {
		return nil, errors.New("desktop telemetry requires actual daemon lifetime")
	}
	if e := parent.Err(); e != nil {
		return nil, e
	}
	inspector, e := daemon.TelemetryInspector()
	if e != nil {
		return nil, e
	}
	if inspector == nil {
		return nil, errors.New("desktop telemetry inspector is unavailable")
	}
	ctx, cancel := context.WithCancel(parent)
	return &TelemetryLifecycle{daemon: daemon, inspector: inspector, capture: capture, ctx: ctx, cancel: cancel}, nil
}
func (l *TelemetryLifecycle) Start(ctx context.Context, host *nativebridge.Host, mode hostreceipt.Mode) error {
	if ctx == nil {
		return errors.New("desktop telemetry requires callback context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	if l.closed || l.started || l.ctx.Err() != nil {
		l.mu.Unlock()
		return errors.New("desktop telemetry callback already accepted or closed")
	}
	l.started = true
	l.startDone = make(chan struct{})
	done := l.startDone
	l.mu.Unlock()
	defer close(done)
	owned, cancel := context.WithCancel(l.ctx)
	stop := context.AfterFunc(ctx, cancel)
	defer func() { stop(); cancel() }()
	if e := owned.Err(); e != nil {
		return e
	}
	receipt, e := l.capture(owned, host, l.inspector, mode)
	if e != nil {
		return e
	}
	if receipt == nil {
		return errors.New("actual native capture returned no receipt")
	}
	if e = owned.Err(); e != nil {
		return e
	}
	registration, e := l.daemon.RegisterTelemetryHost(owned, receipt)
	// A nonnil partial owner is retained even when cancellation/publication failed.
	l.mu.Lock()
	l.registration = registration
	l.mu.Unlock()
	if e != nil {
		return e
	}
	if registration == nil {
		return errors.New("desktop telemetry registration is unavailable")
	}
	return owned.Err()
}
func (l *TelemetryLifecycle) Close(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closeDone != nil && !l.joined {
		select {
		case <-l.closeDone:
			// A completed observation can still leave ownership unresolved.
			// Retry the retained registration, never recapture native state.
			l.closeDone = nil
		default:
		}
	}
	if l.closeDone == nil {
		l.closed = true
		l.cancel()
		l.errorReported = false
		l.closeDone = make(chan struct{})
		done := l.closeDone
		startDone := l.startDone
		go func() {
			if startDone != nil {
				<-startDone
			}
			l.mu.Lock()
			registration := l.registration
			l.mu.Unlock()
			var err error
			joined := true
			if registration != nil {
				err = registration.Close(context.Background())
				joined = registration.ShutdownComplete()
				if !joined && err == nil {
					err = errors.New("desktop telemetry registration did not join")
				}
			}
			l.mu.Lock()
			l.closeErr = err
			l.joined = joined
			l.mu.Unlock()
			close(done)
		}()
	}
	done := l.closeDone
	l.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.errorReported && l.joined {
		return nil
	}
	l.errorReported = true
	return l.closeErr
}
func (l *TelemetryLifecycle) ShutdownComplete() bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closeDone == nil {
		return false
	}
	select {
	case <-l.closeDone:
		return l.joined
	default:
		return false
	}
}

// Drain is the teardown fence: it keeps the retained registration reachable
// through unsuccessful cleanup observations until actual ownership joins. A
// canceled caller must keep this lifecycle and retry before dependent teardown.
// Close remains the single-attempt, deadline-aware API.
func (l *TelemetryLifecycle) Drain(ctx context.Context) error {
	if l == nil {
		return nil
	}
	var first error
	for {
		err := l.Close(ctx)
		if first == nil {
			first = err
		}
		if l.ShutdownComplete() {
			return drainErrors(first, err)
		}
		if ctx.Err() != nil {
			return drainErrors(first, ctx.Err())
		}
		// A failed unjoined Close may finish synchronously. Never spin while
		// native/daemon ownership remains retained, and never invent a retry cap.
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return drainErrors(first, ctx.Err())
		case <-timer.C:
		}
	}
}

func drainErrors(first, last error) error {
	if first == nil {
		return last
	}
	if last == nil || errors.Is(first, last) {
		return first
	}
	return errors.Join(first, last)
}
