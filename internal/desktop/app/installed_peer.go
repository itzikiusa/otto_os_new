package app

import (
	"context"
	"errors"
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/supervisor"
	"otto/internal/processidentity"
	"sync"
	"time"
)

type installedPeerSource interface {
	SubscribePeerChanges() (<-chan supervisor.PeerChange, func(), error)
}
type installedPeerClient interface {
	Close(context.Context) error
	Done() <-chan struct{}
	ShutdownComplete() bool
}
type installedPeerProof interface {
	validate(context.Context, *processidentity.Inspector) error
	Done() <-chan struct{}
}
type installedPeerDriver struct {
	inspector                         func() (*processidentity.Inspector, error)
	capture                           func(context.Context, *nativebridge.Host, *processidentity.Inspector) (installedPeerProof, error)
	connect                           func(context.Context, supervisor.PeerDeployment, *processidentity.Inspector) (installedPeerClient, error)
	activationBudget, activationDelay time.Duration
}

// The public installed path selects the actual driver. Private tests inject
// ownership barriers only, never a public PID/receipt issuer or JS capability.
type installedPeerLifetime struct {
	ctx               context.Context
	cancel            context.CancelFunc
	source            installedPeerSource
	driver            installedPeerDriver
	mu                sync.Mutex
	host              *nativebridge.Host
	started, closed   bool
	ready, done       chan struct{}
	readyOnce         sync.Once
	connected         bool
	lastErr, closeErr error
	admission         *peerAdmission
	admissionChanged  chan struct{}
}

func newInstalledPeerState(parent context.Context, source installedPeerSource, driver installedPeerDriver) *installedPeerLifetime {
	ctx, cancel := context.WithCancel(parent)
	return &installedPeerLifetime{ctx: ctx, cancel: cancel, source: source, driver: driver, ready: make(chan struct{}), done: make(chan struct{}), admissionChanged: make(chan struct{})}
}
func newInstalledPeer(parent context.Context, host *supervisor.Host, selected supervisor.PeerDeployment) (*installedPeerLifetime, error) {
	if parent == nil || parent.Err() != nil {
		return nil, errors.New("installed peer requires a live owning context")
	}
	actual, ok := host.PeerDeployment()
	if !ok || actual != selected || selected.SocketPath == "" || !selected.AllowWailsNativeOrigin {
		return nil, errors.New("installed peer requires the same supervisor's captured deployed endpoint")
	}
	driver, err := platformInstalledPeerDriver()
	if err != nil {
		return nil, err
	}
	return newInstalledPeerState(parent, host, driver), nil
}
func (p *installedPeerLifetime) bind(host *nativebridge.Host, ensureDone <-chan struct{}) error {
	if p == nil || host == nil || ensureDone == nil {
		return errors.New("installed peer requires actual native host and startup owner")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.started || p.ctx.Err() != nil {
		return errors.New("installed peer startup already accepted or closed")
	}
	if p.source == nil || p.driver.inspector == nil || p.driver.capture == nil || p.driver.connect == nil {
		return errors.New("installed peer platform is unavailable")
	}
	changes, unsubscribe, err := p.source.SubscribePeerChanges()
	if err != nil {
		return err
	}
	p.host, p.started = host, true
	go p.run(ensureDone, changes, unsubscribe)
	return nil
}
func (p *installedPeerLifetime) documentReady(ctx context.Context, host *nativebridge.Host) error {
	if ctx == nil {
		return errors.New("installed native document callback requires context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || !p.started || p.host != host || host == nil || p.ctx.Err() != nil {
		return errors.New("installed peer document does not belong to captured native host")
	}
	p.readyOnce.Do(func() { close(p.ready) })
	return nil
}
func (p *installedPeerLifetime) result(connected bool, err error) {
	p.mu.Lock()
	p.connected, p.lastErr = connected, err
	if !connected {
		p.admission = nil
	}
	p.signalAdmissionLocked()
	p.mu.Unlock()
}
func (p *installedPeerLifetime) run(ensureDone <-chan struct{}, changes <-chan supervisor.PeerChange, unsubscribe func()) {
	defer close(p.done)
	defer unsubscribe()
	defer func() { p.mu.Lock(); p.connected = false; p.admission = nil; p.signalAdmissionLocked(); p.mu.Unlock() }()
	select {
	case <-p.ctx.Done():
		return
	case <-p.ready:
	}
	select {
	case <-p.ctx.Done():
		return
	case <-ensureDone:
	}
	var change supervisor.PeerChange
	select {
	case <-p.ctx.Done():
		return
	case v, ok := <-changes:
		if !ok {
			return
		}
		change = v
	}
	// Initial epoch is only a selector snapshot. Consume any coalesced actual
	// ensure completion before the first attempt so it cannot cause a duplicate.
drain:
	for {
		select {
		case v, ok := <-changes:
			if !ok {
				return
			}
			change = v
		default:
			break drain
		}
	}
	inspector, err := p.driver.inspector()
	installedPeerDiagnostic(1, err)
	if err != nil || inspector == nil {
		if err == nil {
			err = errors.New("installed peer Inspector unavailable")
		}
		p.result(false, err)
		return
	}
	for {
		if p.ctx.Err() != nil {
			return
		}
		attempt, cancelAttempt := context.WithCancel(p.ctx)
		changed := make(chan supervisor.PeerChange, 1)
		proofReady := make(chan (<-chan struct{}), 1)
		watchDone := make(chan struct{})
		// Own the watcher before capture/handshake: a source restart must also
		// cancel an old attempt blocked before REG, not only an accepted client.
		go func() {
			defer close(watchDone)
			var nativeDone <-chan struct{}
			for {
				select {
				case <-attempt.Done():
					return
				case nativeDone = <-proofReady:
				case <-nativeDone:
					cancelAttempt()
					return
				case next, ok := <-changes:
					if ok {
						changed <- next
					} else {
						p.cancel()
					}
					cancelAttempt()
					return
				}
			}
		}()
		proof, err := p.driver.capture(attempt, p.host, inspector)
		installedPeerDiagnostic(2, err)
		var client installedPeerClient
		if err == nil && proof == nil {
			err = errors.New("installed native capture returned no proof")
		}
		if err == nil {
			proofReady <- proof.Done()
			err = proof.validate(attempt, inspector)
			installedPeerDiagnostic(3, err)
		}
		if err == nil {
			client, err = p.connectActivation(attempt, cancelAttempt, change.Deployment, inspector, proof)
		}
		if err == nil && client == nil {
			err = errors.New("installed collector admission returned no client")
		}
		if err == nil {
			err = proof.validate(attempt, inspector)
			installedPeerDiagnostic(5, err)
		}
		installedPeerDiagnostic(6, err)
		if err == nil {
			err = p.acceptAdmission(attempt, proof, client, inspector)
		}
		if err != nil {
			p.result(false, err)
		}
		retry := false
		if err == nil {
			select {
			case <-attempt.Done():
			case <-client.Done():
				installedPeerDiagnostic(7, nil)
				p.result(false, errors.New("installed collector connection ended"))
			}
		}
		cancelAttempt()
		<-watchDone
		select {
		case change = <-changed:
			retry = true
		default:
		}
		if proof != nil {
			select {
			case <-proof.Done():
				p.cancel()
			default:
			}
		}
		if client != nil {
			p.joinClient(client)
		} // Retain partial error owners too.
		p.mu.Lock()
		p.connected = false
		p.admission = nil
		p.signalAdmissionLocked()
		p.mu.Unlock()
		if p.ctx.Err() != nil {
			return
		}
		if retry {
			continue
		}
		// No polling: failed attempts/EOF wait for a real source command's
		// settled notification, even if it selected the same generation again.
		select {
		case <-p.ctx.Done():
			return
		case next, ok := <-changes:
			if !ok {
				return
			}
			change = next
		}
	}
}
func (p *installedPeerLifetime) joinClient(client installedPeerClient) {
	err := client.Close(context.Background())
	if !client.ShutdownComplete() {
		<-client.Done()
		err = errors.Join(err, client.Close(context.Background()))
	}
	p.mu.Lock()
	p.closeErr = errors.Join(p.closeErr, err)
	p.mu.Unlock()
}
func (p *installedPeerLifetime) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("installed peer drain requires context")
	}
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.cancel()
		if !p.started {
			close(p.done)
		}
	}
	p.mu.Unlock()
	select {
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p *installedPeerLifetime) ShutdownComplete() bool {
	if p == nil {
		return true
	}
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}
