package app

import (
	"context"
	"errors"
	"sync"
)

// Native termination callbacks must return to AppKit. Exactly one off-main
// owner drains source providers/peers/children, native views and the profile
// fence before allowing a second, final application quit.
type nativeQuitGate struct {
	mu        sync.Mutex
	once      sync.Once
	done      chan struct{}
	ready     bool
	started   bool
	result    error
	fence     func()
	drain     func() error
	finalQuit func()
}

func newNativeQuitGate(fence func(), drain func() error, finalQuit func()) *nativeQuitGate {
	return &nativeQuitGate{done: make(chan struct{}), fence: fence, drain: drain, finalQuit: finalQuit}
}
func (g *nativeQuitGate) ShouldQuit() bool {
	g.mu.Lock()
	ready := g.ready
	g.mu.Unlock()
	if ready {
		return true
	}
	g.once.Do(func() {
		g.mu.Lock()
		g.started = true
		g.mu.Unlock()
		if g.fence != nil {
			g.fence()
		}
		go func() {
			var err error
			if g.drain == nil || g.finalQuit == nil {
				err = errors.New("native quit requires owned drain and final application quit")
			} else {
				err = g.drain()
			}
			g.mu.Lock()
			g.result = err
			g.ready = err == nil
			g.mu.Unlock()
			close(g.done)
			if err == nil {
				g.finalQuit()
			}
		}()
	})
	return false
}
func (g *nativeQuitGate) Done() <-chan struct{} { return g.done }

// Inspection only: v3 invokes OnShutdown on AppKit's main thread. Never join
// a worker here because native retirement must dispatch back to that thread.
func (g *nativeQuitGate) ShutdownError() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ready {
		return nil
	}
	if g.result != nil {
		return g.result
	}
	return errors.New("native shutdown has not proved all borrowers retired")
}

// These handles remain original-object-bound in the framework hook. A queued
// Close is not evidence of a closed NSWindow or a released WKWebView owner.
type nativePrimaryRetirement struct {
	mu                           sync.Mutex
	closeOnce                    sync.Once
	done                         chan struct{}
	release                      func() bool
	published, requested, closed bool
	result                       error
}

func newNativePrimaryRetirement() *nativePrimaryRetirement {
	return &nativePrimaryRetirement{done: make(chan struct{})}
}
func (p *nativePrimaryRetirement) Publish(release func() bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if release == nil || p.published {
		return errors.New("native primary requires a single original close capability")
	}
	p.release = release
	p.published = true
	return nil
}

// Closed is called on AppKit main from the actual WillClose path. The fallback
// v3 event is needed if initialization failed before windows.Factory attached.
func (p *nativePrimaryRetirement) Closed() {
	p.mu.Lock()
	published := p.published
	p.mu.Unlock()
	if !published {
		return
	}
	p.closeOnce.Do(func() {
		p.mu.Lock()
		release := p.release
		p.mu.Unlock()
		var err error
		if release == nil || !release() {
			err = errors.New("native primary original owner release refused")
		}
		p.mu.Lock()
		p.result = err
		p.closed = true
		p.mu.Unlock()
		close(p.done)
	})
}
func (p *nativePrimaryRetirement) Retire(ctx context.Context, requestClose func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	if !p.published {
		p.mu.Unlock()
		return nil
	}
	if p.closed {
		err := p.result
		p.mu.Unlock()
		return err
	}
	first := !p.requested
	p.requested = true
	p.mu.Unlock()
	if first {
		if requestClose == nil {
			return errors.New("native primary close transport unavailable")
		}
		requestClose()
	}
	select {
	case <-p.done:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.result
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AllowClose is inspected by the public WindowClosing hook. Ordinary close
// requests still travel through the existing pane/registry close policy.
func (p *nativePrimaryRetirement) AllowClose() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requested
}

func (g *nativeQuitGate) Closing() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.started }
