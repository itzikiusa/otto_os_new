//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"otto/internal/desktopipc"
	"otto/internal/state"
	"otto/internal/telemetrycollector"
	"path/filepath"
	"sync"
)

type desktopPeerOptions struct {
	Store *state.Store
	// These selectors are captured trusted composition inputs, never page/PID
	// arguments. Preserve explicit OS path aliases; do not clean or fence folders.
	SocketPath        string
	TrustedExecutable desktopipc.Artifact
}

// desktopPeerRuntime owns only the private installed-host listener, one serial
// admitted peer and its actual collector registration. It borrows telemetry and
// Store. Root must close/join it before telemetry, Usage, Inspector or Store.
// Construction creates no endpoint, hashes no artifact and starts no goroutine.
type desktopPeerRuntime struct {
	telemetry                           *telemetryRuntime
	options                             desktopPeerOptions
	serviceDone                         <-chan struct{}
	ctx                                 context.Context
	cancel                              context.CancelFunc
	mu                                  sync.Mutex
	started, running, closed            bool
	server                              *desktopipc.Server
	registration                        *telemetrycollector.DesktopRegistration
	peer                                *desktopipc.VerifiedPeer
	pending                             *desktopipc.PendingPeer
	startDone, runDone, watchDone, done chan struct{}
	once                                sync.Once
	lastError, closeErr                 error
}

func newDesktopPeerRuntime(parent context.Context, telemetry *telemetryRuntime, o desktopPeerOptions) (*desktopPeerRuntime, error) {
	digest, err := hex.DecodeString(o.TrustedExecutable.SHA256)
	if parent == nil || telemetry == nil || o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || !filepath.IsAbs(o.SocketPath) || !filepath.IsAbs(o.TrustedExecutable.Path) || err != nil || len(digest) != 32 {
		return nil, errors.New("installed peer listener requires captured absolute endpoint/artifact, recorded digest and actual state")
	}
	if err = parent.Err(); err != nil {
		return nil, err
	}
	telemetry.mu.Lock()
	valid := !telemetry.closed && telemetry.ctx != nil && telemetry.ctx.Err() == nil && telemetry.service != nil && telemetry.inspector != nil && telemetry.usage != nil && telemetry.usage.budgets != nil && telemetry.usage.budgets.UsesStore(o.Store)
	telemetry.mu.Unlock()
	if !valid {
		return nil, errors.New("installed peer listener requires its actual live telemetry/Usage/Store owner")
	}
	lifetime, ok := telemetry.service.DesktopPeerBinding(telemetry.inspector)
	if !ok {
		return nil, errors.New("installed peer listener requires the same native-pending sampler and Inspector")
	}
	ctx, cancel := context.WithCancel(parent)
	return &desktopPeerRuntime{telemetry: telemetry, options: o, serviceDone: lifetime, ctx: ctx, cancel: cancel, startDone: make(chan struct{}), runDone: make(chan struct{}), watchDone: make(chan struct{}), done: make(chan struct{})}, nil
}
func (r *desktopPeerRuntime) Start(ctx context.Context) error {
	if r == nil || ctx == nil {
		return errors.New("installed peer startup requires actual owner and context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed || r.started || r.ctx.Err() != nil {
		r.mu.Unlock()
		return desktopipc.ErrClosed
	}
	r.started = true
	r.mu.Unlock()
	defer close(r.startDone)
	callbackDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(callbackDone); r.cancel() })
	var stopOnce sync.Once
	stopCaller := func() {
		stopOnce.Do(func() {
			if !stop() {
				<-callbackDone
			}
		})
	}
	defer stopCaller()
	// This is the actual same SQLite profile, not a caller-supplied directory or
	// string adoption claim. Recheck late validation-only markers before binding.
	dir, err := ownedStateDirectory(r.ctx, r.options.Store)
	if err != nil {
		return err
	}
	if err = refuseValidationOnly(dir); err != nil {
		return err
	}
	if _, ok := r.telemetry.service.DesktopPeerBinding(r.telemetry.inspector); !ok {
		return errors.New("borrowed native telemetry lifetime ended before peer startup")
	}
	server, err := desktopipc.Listen(r.ctx, desktopipc.Options{Mode: desktopipc.CollectorAdmission, SocketPath: r.options.SocketPath, OwnerUID: uint32(os.Getuid()), TrustedExecutable: r.options.TrustedExecutable, Inspector: r.telemetry.inspector})
	stopCaller()
	if err != nil {
		return err
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil || ctx.Err() != nil {
		r.mu.Unlock()
		closeErr := server.Close(context.Background())
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), closeErr)
		}
		return errors.Join(desktopipc.ErrClosed, closeErr)
	}
	if _, ok := r.telemetry.service.DesktopPeerBinding(r.telemetry.inspector); !ok {
		r.mu.Unlock()
		return errors.Join(errors.New("borrowed native telemetry lifetime ended during peer startup"), server.Close(context.Background()))
	}
	r.server = server
	r.running = true
	go r.run(server)
	go func() {
		defer close(r.watchDone)
		select {
		case <-r.ctx.Done():
		case <-r.serviceDone:
			r.cancel()
		case <-r.telemetry.ctx.Done():
			r.cancel()
		}
	}()
	r.mu.Unlock()
	return nil
}
func (r *desktopPeerRuntime) run(server *desktopipc.Server) {
	defer close(r.runDone)
	for {
		pending, err := server.AcceptPending(r.ctx)
		desktopPeerDiagnostic(1, err)
		if err != nil {
			if r.ctx.Err() != nil {
				return
			}
			r.mu.Lock()
			r.lastError = err
			r.mu.Unlock()
			if errors.Is(err, desktopipc.ErrClosed) || server.ShutdownComplete() {
				r.cancel()
				return
			}
			continue
		}
		peer := pending.Peer()
		registration, err := r.telemetry.service.AdmitDesktopPeer(r.ctx, pending)
		desktopPeerDiagnostic(2, err)
		if err != nil {
			r.mu.Lock()
			r.lastError = err
			r.mu.Unlock()
			if r.ctx.Err() != nil {
				return
			}
			continue
		}
		r.mu.Lock()
		live := !r.closed && r.ctx.Err() == nil
		if live {
			r.pending, r.peer, r.registration = pending, peer, registration
		}
		r.mu.Unlock()
		if live {
			select {
			case <-r.ctx.Done():
			case <-peer.Done():
			}
		}
		// Join the actual registration's native reads/publication before peer and
		// final listener ownership. Caller cancellation cannot skip this cleanup.
		cleanup, cancel := context.WithCancel(context.Background())
		joinErr := errors.Join(registration.Close(cleanup), peer.Close(cleanup), pending.Close(cleanup))
		cancel()
		r.mu.Lock()
		if r.registration == registration {
			r.pending, r.peer, r.registration = nil, nil, nil
		}
		r.closeErr = errors.Join(r.closeErr, joinErr)
		r.mu.Unlock()
		if r.ctx.Err() != nil {
			return
		}
	}
}
func (r *desktopPeerRuntime) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("nil installed peer close context")
	}
	r.once.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		if !r.started {
			close(r.startDone)
		}
		r.mu.Unlock()
		go func() {
			<-r.startDone
			r.mu.Lock()
			server, running := r.server, r.running
			r.mu.Unlock()
			if running {
				<-r.runDone
				<-r.watchDone
			}
			var listenerErr error
			if server != nil {
				listenerErr = server.Close(context.Background())
			}
			r.mu.Lock()
			r.closeErr = errors.Join(r.closeErr, listenerErr)
			r.mu.Unlock()
			close(r.done)
		}()
	})
	select {
	case <-r.done:
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *desktopPeerRuntime) ShutdownComplete() bool {
	if r == nil {
		return true
	}
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// ListenerReady observes the original successfully bound IPC server owner. It
// never treats endpoint spelling/configuration as native-peer readiness.
func (r *desktopPeerRuntime) ListenerReady() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running && !r.closed && r.ctx.Err() == nil && r.server != nil && !r.server.ShutdownComplete()
}
