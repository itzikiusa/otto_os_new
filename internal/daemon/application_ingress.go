package daemon

import (
	"context"
	"net/http"
	"sync"
)

// applicationIngress owns only accepted request IO and transport interruption.
// Repository, bus, manager and native-job owners remain the application's.
// Writers pass through unchanged, preserving upgrade/flush/controller behavior.
type applicationIngress struct {
	http       *borrowedHTTP
	transports []func()
	finish     sync.Once
	start      sync.Once
	stops      sync.WaitGroup
}

func newApplicationIngress(parent context.Context, leaf http.Handler, transports ...func()) (*applicationIngress, error) {
	h, e := newBorrowedHTTP(parent, leaf)
	if e != nil {
		return nil, e
	}
	return &applicationIngress{http: h, transports: append([]func(){}, transports...)}, nil
}
func (h *applicationIngress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.http.ServeHTTP(w, r)
}

// BeginClose fences/cancels ingress and STARTS every transport stop without
// waiting. A domain Close may itself need one of those stops to release a
// stream, so transport interruption cannot wait until domain Close returns.
func (h *applicationIngress) BeginClose() {
	if h == nil {
		return
	}
	h.http.BeginClose()
	h.start.Do(func() {
		for _, stop := range h.transports {
			if stop != nil {
				h.stops.Add(1)
				go func(stop func()) { defer h.stops.Done(); stop() }(stop)
			}
		}
	})
}

// Close joins independently owned HTTP/socket transport stops and then every
// original request/body callback. It never releases shared bus/Store/native
// owners, including when domain shutdown was unproved. No worker is detached.
func (h *applicationIngress) Close() {
	if h == nil {
		return
	}
	h.BeginClose()
	h.finish.Do(func() { h.stops.Wait(); h.http.Wait() })
}
