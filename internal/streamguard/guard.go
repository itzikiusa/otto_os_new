// Package streamguard rechecks live authorization while streaming response data.
// Its interval and ordering mirror otto-connections/src/stream_guard.rs.
package streamguard

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

const GuardRecheck = time.Second

func RecheckDue(last *time.Time, now time.Time) bool {
	return last == nil || now.Sub(*last) >= GuardRecheck
}

// GuardBody checks authorization before the first read and once per second
// while idle. A refusal ends the body normally; underlying read errors survive.
// authorized must honor context cancellation. The body's Close must interrupt
// a pending Read, as HTTP response bodies and process pipes do. Close cancels
// and joins both operations, so their resources cannot outlive the wrapper.
func GuardBody(ctx context.Context, body io.ReadCloser, authorized func(context.Context) bool) (io.ReadCloser, error) {
	if ctx == nil || body == nil || authorized == nil {
		return nil, errors.New("stream guard requires context, body, and authorization")
	}
	ctx, cancel := context.WithCancel(ctx)
	g := &guardedBody{ctx: ctx, cancel: cancel, body: body, authorized: authorized}
	g.stopClose = context.AfterFunc(ctx, func() { g.closeBody() })
	return g, nil
}

type guardedBody struct {
	ctx         context.Context
	cancel      context.CancelFunc
	body        io.ReadCloser
	authorized  func(context.Context) bool
	readMu      sync.Mutex
	closeOnce   sync.Once
	closeErr    error
	stopClose   func() bool
	lastChecked *time.Time
}

func (g *guardedBody) closeBody() { g.closeOnce.Do(func() { g.closeErr = g.body.Close() }) }

func (g *guardedBody) Close() error {
	g.cancel()
	g.closeBody()
	// Read owns any outstanding authorization callback and reader goroutine.
	g.readMu.Lock()
	g.readMu.Unlock()
	g.stopClose()
	return g.closeErr
}

type readResult struct {
	n   int
	err error
}

func (g *guardedBody) Read(p []byte) (int, error) {
	g.readMu.Lock()
	defer g.readMu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if g.ctx.Err() != nil {
		return 0, io.EOF
	}
	check := func() bool {
		if !RecheckDue(g.lastChecked, time.Now()) {
			return true
		}
		if !g.authorized(g.ctx) || g.ctx.Err() != nil {
			return false
		}
		// Source records completion time, not the start of a slow check.
		now := time.Now()
		g.lastChecked = &now
		return true
	}
	if !check() {
		g.cancel()
		g.closeBody()
		return 0, io.EOF
	}
	result := make(chan readResult, 1)
	go func() { n, err := g.body.Read(p); result <- readResult{n, err} }()
	timer := time.NewTimer(GuardRecheck)
	defer timer.Stop()
	for {
		select {
		case r := <-result:
			return r.n, r.err
		case <-g.ctx.Done():
			g.closeBody()
			<-result
			return 0, io.EOF
		case <-timer.C:
			if !check() {
				g.cancel()
				g.closeBody()
				<-result
				return 0, io.EOF
			}
			timer.Reset(GuardRecheck)
		}
	}
}
