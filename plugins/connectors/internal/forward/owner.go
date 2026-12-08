// Package forward owns local forwards on one already authenticated private
// OpenSSH master. The master owner provides its authoritative reaped signal.
package forward

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrClosed    = errors.New("OpenSSH forward owner is closed")
	ErrCancelled = errors.New("OpenSSH forward lease cancelled")
	ErrAbsent    = errors.New("OpenSSH has no such forward")
)

const controlTimeout = 5 * time.Second

type Control interface {
	Forward(context.Context, string) error
	Cancel(context.Context, string) error
}

type Owner struct {
	control      Control
	masterReaped <-chan struct{}
	mu           sync.Mutex
	waiting      map[uint16]*Lease
	closed       bool
}

func NewOwner(control Control, masterReaped <-chan struct{}) (*Owner, error) {
	if control == nil || masterReaped == nil {
		return nil, errors.New("OpenSSH control and master reaping signal are required")
	}
	return &Owner{control: control, masterReaped: masterReaped, waiting: make(map[uint16]*Lease)}, nil
}

type Lease struct {
	owner           *Owner
	spec            string
	port            uint16
	ready           chan struct{}
	stopped         chan struct{}
	released        chan struct{}
	mu              sync.Mutex
	cancelled       chan struct{}
	cancelRequested bool
	startupErr      error
	cleanupErr      error
}

// Begin registers ownership before any OpenSSH command can apply the bind.
// AwaitReady exposes the port only once OpenSSH acknowledges this exact spec.
func (o *Owner) Begin(ctx context.Context, host string, port uint16) (*Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if !validHost(host) || port == 0 {
		return nil, errors.New("invalid local forwarding destination")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	local := uint16(listener.Addr().(*net.TCPAddr).Port)
	spec := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(local))) + ":" + net.JoinHostPort(host, strconv.Itoa(int(port)))
	o.mu.Lock()
	defer o.mu.Unlock()
	select {
	case <-o.masterReaped:
		return nil, ErrClosed
	default:
	}
	if o.closed {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if o.waiting[local] != nil {
		return nil, errors.New("local port is held by a pending forward")
	}
	lease := &Lease{owner: o, spec: spec, port: local, ready: make(chan struct{}), stopped: make(chan struct{}), released: make(chan struct{}), cancelled: make(chan struct{})}
	o.waiting[local] = lease
	// The reservation avoids selecting a port this owner is currently opening.
	// Another process can still win the bind. Only the control ack makes it ready.
	if err := listener.Close(); err != nil {
		delete(o.waiting, local)
		return nil, err
	}
	go lease.run()
	return lease, nil
}

// Released closes when this forward is confirmed absent. A failed control
// rollback may leave the lease owned until its master has been reaped.
func (l *Lease) Released() <-chan struct{} { return l.released }

func validHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
		return true
	}
	if len(host) == 0 || len(host) > 253 || host[0] == '-' {
		return false
	}
	for _, c := range []byte(host) {
		if c != '.' && c != '-' && c != '_' && !(c >= '0' && c <= '9') && !(c >= 'A' && c <= 'Z') && !(c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

func (l *Lease) AwaitReady(ctx context.Context) (uint16, error) {
	select {
	case <-ctx.Done():
		l.requestCancel()
		return 0, ctx.Err()
	case <-l.ready:
	}
	if err := ctx.Err(); err != nil {
		l.requestCancel()
		return 0, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancelRequested {
		return 0, ErrCancelled
	}
	if l.startupErr != nil {
		return 0, l.startupErr
	}
	select {
	case <-l.owner.masterReaped:
		return 0, ErrClosed
	default:
	}
	return l.port, nil
}

func (l *Lease) requestCancel() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.cancelRequested {
		l.cancelRequested = true
		close(l.cancelled)
	}
}

// Cancel prevents publication of a pending lease and waits for its exact
// rollback. If the caller stops waiting, ownership stays with this lease.
func (l *Lease) Cancel(ctx context.Context) error {
	l.requestCancel()
	select {
	case <-l.owner.masterReaped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-l.stopped:
		select {
		case <-l.owner.masterReaped:
			return nil
		default:
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.cleanupErr
	}
}

func (l *Lease) run() {
	select {
	case <-l.cancelled:
		l.publishStart(ErrCancelled)
		l.finish(nil)
		return
	case <-l.owner.masterReaped:
		l.publishStart(ErrClosed)
		l.finish(nil)
		return
	default:
	}

	// An OpenSSH control client may be dropped after the master applied its
	// bind. Let the command finish or hit its own bound before issuing cancel.
	ctx, end := context.WithTimeout(context.Background(), controlTimeout)
	bindErr := l.owner.control.Forward(ctx, l.spec)
	end()
	l.publishStart(bindErr)
	if bindErr == nil {
		select {
		case <-l.owner.masterReaped:
			l.finish(nil)
			return
		case <-l.cancelled:
		}
	}

	// A lost or failed control reply may still correspond to an applied bind.
	// Resolve ownership only through the exact cancel or master reaping.
	ctx, end = context.WithTimeout(context.Background(), controlTimeout)
	err := l.owner.control.Cancel(ctx, l.spec)
	end()
	if errors.Is(err, ErrAbsent) {
		err = nil
	}
	select {
	case <-l.owner.masterReaped:
		err = nil
	default:
	}
	l.finish(err)
}

func (l *Lease) publishStart(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.startupErr = err
	close(l.ready)
}

func (l *Lease) finish(err error) {
	if err == nil {
		l.remove()
	}
	l.mu.Lock()
	if err != nil {
		l.cleanupErr = fmt.Errorf("could not confirm OpenSSH forward teardown: %w", err)
	}
	close(l.stopped)
	l.mu.Unlock()
	if err != nil {
		// A negative reply can never drop an unresolved listener's ownership.
		// Master reaping closes every listener belonging to this generation.
		<-l.owner.masterReaped
		l.remove()
	}
}

func (l *Lease) remove() {
	l.owner.mu.Lock()
	delete(l.owner.waiting, l.port)
	l.owner.mu.Unlock()
	close(l.released)
}

// Close stops admission and waits for all of this owner's forwards. The
// authenticated master is shared with its external owner and remains live.
func (o *Owner) Close(ctx context.Context) error {
	o.mu.Lock()
	o.closed = true
	leases := make([]*Lease, 0, len(o.waiting))
	for _, lease := range o.waiting {
		leases = append(leases, lease)
	}
	o.mu.Unlock()
	for _, lease := range leases {
		lease.requestCancel()
	}
	var failures []error
	for _, lease := range leases {
		failures = append(failures, lease.Cancel(ctx))
	}
	return errors.Join(failures...)
}
